//go:build integration

package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	"github.com/aero/aero-id/internal/config"
	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/sso/authzpb"
)

const (
	pressureMainConnections  = 4
	pressureProbeConnections = 2
	pressureReadySamples     = 16
	pressureReadyConcurrency = 2
	pressureSyncJobs         = 4
)

// This test measures one controlled local schedule. Readiness has its own pool;
// Sync must wait for the main pool. It makes no claim about tenant fairness,
// authenticated request latency, source execution, or throughput in deployment.
func TestNodeRolesPostgresReadinessAndSyncUnderMainPoolPressure(t *testing.T) {
	cfg, fixture := bootConfigFromShippedFile(t)
	cfg.SSO.Endpoint = startPressureAuthorizer(t)
	cfg.SSO.AuthZClientID = "aero-id"
	cfg.SSO.ReadinessCritical = false
	cfg.Server.HTTP.ShutdownTimeout = 2 * time.Second
	// Keep unrelated empty pollers outside this observation window.
	cfg.Callback.WorkerInterval = time.Hour
	cfg.Outbox.PollInterval = time.Hour
	unusedStorage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(unusedStorage.Close)
	cfg.Storage = config.StorageConfig{Type: "s3", S3: config.S3StorageConfig{
		Region: "us-east-1", Bucket: "role-pressure-fixture", Endpoint: unusedStorage.URL,
		AccessKey: "fixture-access", SecretKey: "fixture-secret", UsePathStyle: true,
	}}
	transport := &http.Transport{MaxConnsPerHost: pressureReadyConcurrency}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	for _, arm := range []struct {
		name  string
		roles []config.NodeRole
	}{
		{"combined", []config.NodeRole{config.NodeRoleCombined}},
		{"split", []config.NodeRole{config.NodeRoleAPI, config.NodeRoleWorker}},
	} {
		t.Run(arm.name, func(t *testing.T) {
			apps := openPressureApps(t, cfg, arm.roles)
			measureRolePressure(t, ctx, client, fixture, cfg, apps)
		})
	}
}

func openPressureApps(t *testing.T, base *config.Config, roles []config.NodeRole) []*App {
	t.Helper()
	apps := make([]*App, 0, len(roles))
	for _, role := range roles {
		cfg := *base
		cfg.App.NodeRole = role
		cfg.Database.MaxOpenConns = (pressureMainConnections + pressureProbeConnections) / len(roles)
		cfg.Database.HealthMaxOpenConns = pressureProbeConnections / len(roles)
		cfg.Database.MaxIdleConns = pressureMainConnections / len(roles) / 2
		application := openRoleFixtureApp(t, &cfg)
		if application.sqlDB.Stats().MaxOpenConnections != pressureMainConnections/len(roles) || application.healthSQLDB == nil ||
			application.healthSQLDB.Stats().MaxOpenConnections != pressureProbeConnections/len(roles) {
			t.Fatalf("role %s did not get its main and probe budgets", role)
		}
		if (application.stopSyncJobs != nil) != (role != config.NodeRoleAPI) {
			t.Fatalf("role %s has unexpected Sync worker ownership", role)
		}
		runCtx, stop := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- application.Run(runCtx) }()
		t.Cleanup(func() {
			stop()
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(5 * time.Second):
				t.Error("pressure fixture application did not stop")
			}
		})
		apps = append(apps, application)
	}
	return apps
}

func measureRolePressure(t *testing.T, ctx context.Context, client *http.Client, fixture *gorm.DB, cfg *config.Config, apps []*App) {
	t.Helper()
	urls := make([]string, len(apps))
	for i, application := range apps {
		urls[i] = "http://" + application.httpLis.Addr().String() + "/readyz"
		if _, err := pressureReady(ctx, client, urls[i]); err != nil {
			t.Fatal(err)
		}
	}
	release := holdPressureMainPools(t, ctx, apps)
	worker := apps[len(apps)-1]
	before := worker.sqlDB.Stats()
	jobs := seedPressureSyncJobs(t, ctx, fixture, cfg)
	awaitPressureMainWait(t, ctx, worker.sqlDB, before.WaitCount)
	ready := observePressureReadiness(t, ctx, client, urls)
	for _, application := range apps {
		if stats := application.sqlDB.Stats(); stats.InUse != stats.MaxOpenConnections {
			t.Fatalf("role %s main pool was released during readiness observation: %+v", application.cfg.App.NodeRole, stats)
		}
	}
	for _, job := range pressureSyncStates(t, ctx, fixture, jobs) {
		if job.Status != domain.SyncJobPending || job.Attempt != 0 || job.Audits != 0 {
			t.Fatalf("background job advanced while main pools were held: %+v", job)
		}
	}
	releaseStarted := time.Now()
	release()
	settled := awaitPressureSyncDeferrals(t, ctx, fixture, jobs, releaseStarted)
	after := worker.sqlDB.Stats()
	median := (ready[(len(ready)-1)/2] + ready[len(ready)/2]) / 2
	t.Logf("main capacity=%d, probe capacity=%d, ready observations=%d (%d per role, concurrency=%d), median=%s, max=%s",
		pressureMainConnections, pressureProbeConnections, len(ready), len(ready)/len(apps), pressureReadyConcurrency, median, ready[len(ready)-1])
	t.Logf("main-pool worker wait delta=%d, wait duration delta=%s, queued throughout saturation=%d, durable deferrals after release=%d, observed release-to-deferral range=%s to %s",
		after.WaitCount-before.WaitCount, after.WaitDuration-before.WaitDuration, len(jobs), len(settled), settled[0], settled[len(settled)-1])
}

func holdPressureMainPools(t *testing.T, ctx context.Context, apps []*App) func() {
	t.Helper()
	var held []*sql.Conn
	release := func() {
		for _, conn := range held {
			if err := conn.Close(); err != nil {
				t.Error(err)
			}
		}
		held = nil
	}
	t.Cleanup(release)
	for _, application := range apps {
		for range application.sqlDB.Stats().MaxOpenConnections {
			conn, err := application.sqlDB.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			held = append(held, conn)
		}
	}
	return release
}

func awaitPressureMainWait(t *testing.T, ctx context.Context, pool *sql.DB, before int64) {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for pool.Stats().WaitCount <= before {
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("worker's main pool did not observe contention: %v", ctx.Err())
		}
	}
}

func pressureReady(ctx context.Context, client *http.Client, url string) (time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	started := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	var body struct{ Checks map[string]string }
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return 0, err
	}
	if resp.StatusCode != http.StatusOK || body.Checks["database"] != "ok" {
		return 0, fmt.Errorf("readiness HTTP %d, checks %v", resp.StatusCode, body.Checks)
	}
	return time.Since(started), nil
}

func observePressureReadiness(t *testing.T, ctx context.Context, client *http.Client, urls []string) []time.Duration {
	t.Helper()
	samples := make([]time.Duration, pressureReadySamples)
	group, groupCtx := errgroup.WithContext(ctx)
	for lane := range pressureReadyConcurrency {
		group.Go(func() error {
			for index := lane; index < len(samples); index += pressureReadyConcurrency {
				url := urls[(index/pressureReadyConcurrency)%len(urls)]
				elapsed, err := pressureReady(groupCtx, client, url)
				if err != nil {
					return err
				}
				samples[index] = elapsed
			}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(samples)
	return samples
}

func seedPressureSyncJobs(t *testing.T, ctx context.Context, db *gorm.DB, cfg *config.Config) []domain.ID {
	t.Helper()
	tenant := "pressure-" + idgen.NewID().String()
	actor := tenant + "-initiator"
	ledger := repository.NewAuditLedgerRepository(db, repository.AuditLedgerConfig{SigningKey: cfg.AuditLedger.SigningKey})
	account, err := repository.NewAccountRepository(db, ledger).EnsureByIdentity(ctx, tenant, "snaplink", actor, actor, cfg.Account.Region)
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.NewRegionDirectoryRepository(db, ledger).EnsureDirectory(ctx, tenant, account.ID, cfg.Account.Region, "v1"); err != nil {
		t.Fatal(err)
	}
	repo := repository.NewSyncJobRepository(db, ledger)
	ids := make([]domain.ID, 0, pressureSyncJobs)
	for range pressureSyncJobs {
		id := idgen.NewID()
		job := &domain.SyncJob{ID: id, AccountID: account.ID, ActorUID: actor, TenantID: tenant, IdempotencyKey: id.String(),
			JobType: domain.SyncJobSync, Status: domain.SyncJobPending, Request: map[string]any{"datasets": []string{"snaplink.identity"}}}
		if err := repo.Create(ctx, job); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

type pressureSyncState struct {
	ID        domain.ID
	Status    domain.SyncJobStatus
	Attempt   int
	ErrorCode string
	Audits    int
}

func pressureSyncStates(t *testing.T, ctx context.Context, db *gorm.DB, jobs []domain.ID) []pressureSyncState {
	t.Helper()
	var rows []pressureSyncState
	if err := db.WithContext(ctx).Raw(`SELECT j.id, j.status, j.attempt, j.error_code,
		(SELECT count(*) FROM audit_ledger a WHERE a.resource_id = j.id::text AND a.tenant_id = j.tenant_id
		 AND a.action = 'sync.execution.blocked' AND a.payload->>'error_code' = 'sync.authorization_denied') AS audits
		FROM sync_jobs j WHERE j.id IN ?`, jobs).Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(jobs) {
		t.Fatalf("observed %d jobs, want %d", len(rows), len(jobs))
	}
	return rows
}

func awaitPressureSyncDeferrals(t *testing.T, ctx context.Context, db *gorm.DB, jobs []domain.ID, releaseStarted time.Time) []time.Duration {
	t.Helper()
	observed := make(map[domain.ID]time.Duration, len(jobs))
	tick := time.NewTicker(15 * time.Millisecond)
	defer tick.Stop()
	for {
		rows := pressureSyncStates(t, ctx, db, jobs)
		for _, job := range rows {
			if job.Status == domain.SyncJobPending && job.Attempt == 1 && job.ErrorCode == "sync.authorization_denied" && job.Audits == 1 {
				if _, seen := observed[job.ID]; !seen {
					observed[job.ID] = time.Since(releaseStarted)
				}
			}
		}
		if len(observed) == len(jobs) {
			latencies := make([]time.Duration, 0, len(jobs))
			for _, elapsed := range observed {
				latencies = append(latencies, elapsed)
			}
			slices.Sort(latencies)
			return latencies
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("expected %d durable first-attempt deferrals after release, last state %+v: %v", len(jobs), rows, ctx.Err())
		}
	}
}

type pressureAuthorizer struct {
	authzpb.UnimplementedAuthorizerServer
}

func (pressureAuthorizer) Check(_ context.Context, _ *authzpb.CheckRequest) (*authzpb.CheckResponse, error) {
	// A valid local denial exercises the worker's real claim and audited
	// settlement without depending on a connector or granting source authority.
	return &authzpb.CheckResponse{Allowed: false}, nil
}

func startPressureAuthorizer(t *testing.T) string {
	t.Helper()
	listener := occupyLoopback(t)
	server := grpc.NewServer()
	authzpb.RegisterAuthorizerServer(server, pressureAuthorizer{})
	t.Cleanup(server.Stop)
	go func() { _ = server.Serve(listener) }()
	return listener.Addr().String()
}
