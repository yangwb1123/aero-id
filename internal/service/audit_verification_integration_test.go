//go:build integration

package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/repository/testpg"
)

func TestAuditVerificationPostgresAuditLockDeadline(t *testing.T) {
	db := testpg.Start(t)
	testpg.Migrate(t, db, filepath.Join(testpg.RepoRoot(t), "migrations"))
	cfg := repository.AuditLedgerConfig{SigningKey: "verification-lock-deadline-key-0123456789"}
	ledger := NewAuditLedgerService(repository.NewAuditLedgerRepository(db, cfg))
	repo, err := repository.NewAuditVerificationRepository(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewAuditVerificationService(repo, ledger, &auditVerificationPermissionFake{allow: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := auditVerificationContext(t)
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("service call must have no caller deadline")
	}
	if err := ledger.Record(ctx, AuditFactInput{Action: "test.seed", PartitionKey: "p"}); err != nil {
		t.Fatal(err)
	}
	req := domain.AuditVerificationRequest{Source: "aero-id", Partition: "p"}
	scope := domain.AuditVerificationScope{Tenant: "tenant", Actor: "actor", Client: "console", Issuer: "issuer"}
	partition := buildAuditFact(ctx, auditVerificationPageFact(scope, req, nil, nil)).PartitionKey
	if partition != "tenant:actor" {
		t.Fatalf("unexpected actual append partition: %q", partition)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	// This independent holder deadline is a teardown safety net, never the
	// context passed to VerifyPage; the lock remains held through its result.
	holderCtx, cancelHolder := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancelHolder()
	holder, err := sqlDB.BeginTx(holderCtx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback()
	if _, err := holder.ExecContext(holderCtx, "SELECT pg_advisory_xact_lock(hashtext($1))", partition); err != nil {
		t.Fatal(err)
	}
	assertHeld := func() {
		t.Helper()
		probeCtx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		var available bool
		if err := db.WithContext(probeCtx).Raw("SELECT pg_try_advisory_xact_lock(hashtext(?))", partition).Scan(&available).Error; err != nil || available {
			t.Fatalf("independent append lock not held: available=%v err=%v", available, err)
		}
	}
	assertHeld()
	type result struct {
		page *domain.AuditVerificationPage
		err  error
	}
	done := make(chan result, 1)
	finished := make(chan struct{})
	t.Cleanup(func() {
		_ = holder.Rollback()
		cancelHolder()
		select {
		case <-finished:
		case <-time.After(2 * time.Second):
			t.Error("service did not unwind after watchdog cleanup released independent lock")
		}
	})
	started := time.Now()
	go func() {
		defer close(finished)
		page, err := svc.VerifyPage(ctx, req)
		done <- result{page, err}
	}()
	watchdog := time.NewTimer(6500 * time.Millisecond)
	defer watchdog.Stop()
	var got result
	select {
	case got = <-done:
	case <-watchdog.C:
		t.Fatal("no server workflow deadline: append still blocked while independent lock remains held")
	}
	elapsed := time.Since(started)
	var ae *apperr.AppError
	if got.page != nil || !errors.As(got.err, &ae) || ae.Code != "audit.ingest_failed" || ae.HTTP != 503 {
		t.Fatalf("blocked durable audit leaked page/wrong error: %+v %v", got.page, got.err)
	}
	if elapsed < 4500*time.Millisecond || elapsed > 6500*time.Millisecond {
		t.Fatalf("server workflow budget not enforced: %s", elapsed)
	}
	assertHeld()
	t.Logf("no-caller-deadline append returned %s/%d in %s while independent partition lock remained held", ae.Code, ae.HTTP, elapsed)
	if err := holder.Rollback(); err != nil {
		t.Fatal(err)
	}
	cancelHolder()
	recoveryCtx, cancelRecovery := context.WithTimeout(ctx, 2*time.Second)
	defer cancelRecovery()
	if err := sqlDB.PingContext(recoveryCtx); err != nil {
		t.Fatal(err)
	}
	page, err := svc.VerifyPage(recoveryCtx, req)
	if err != nil || page == nil || !page.Verified || !page.Complete {
		t.Fatalf("connection/page recovery failed: %+v %v", page, err)
	}
	var facts int64
	if err := db.WithContext(recoveryCtx).Raw("SELECT count(*) FROM audit_ledger WHERE action = 'audit.chain.verification_page'").Scan(&facts).Error; err != nil || facts != 1 {
		t.Fatalf("canceled lock append committed or recovery audit absent: facts=%d err=%v", facts, err)
	}
}

func TestAuditVerificationPostgresDurablePagesAndFailureAudit(t *testing.T) {
	db := testpg.Start(t)
	testpg.Migrate(t, db, filepath.Join(testpg.RepoRoot(t), "migrations"))
	cfg := repository.AuditLedgerConfig{SigningKey: "verification-service-pg-key-0123456789"}
	ledger := NewAuditLedgerService(repository.NewAuditLedgerRepository(db, cfg))
	repo, err := repository.NewAuditVerificationRepository(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	permission := &auditVerificationPermissionFake{allow: true}
	svc, err := NewAuditVerificationService(repo, ledger, permission)
	if err != nil {
		t.Fatal(err)
	}
	ctx := auditVerificationContext(t)
	for range 3 {
		if err := ledger.Record(ctx, AuditFactInput{Action: "test.seed", PartitionKey: "actor", Payload: map[string]any{"n": int64(9007199254740993)}}); err != nil {
			t.Fatal(err)
		}
	}
	first, err := svc.VerifyPage(ctx, domain.AuditVerificationRequest{Source: "aero-id", Partition: "actor", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if first.Complete || first.Verified || first.Head.ChainSequence != 3 {
		t.Fatalf("first: %+v", first)
	}
	last, err := svc.VerifyPage(ctx, domain.AuditVerificationRequest{Cursor: first.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if !last.Verified || !last.Complete || last.Head != first.Head || last.VerifiedCount != 3 {
		t.Fatalf("last: %+v", last)
	}
	if _, err := svc.VerifyPage(ctx, domain.AuditVerificationRequest{Cursor: first.NextCursor}); err != nil {
		t.Fatal(err)
	}
	empty, err := svc.VerifyPage(ctx, domain.AuditVerificationRequest{Source: "aero-id", Partition: "empty"})
	if err != nil || !empty.Empty || empty.Verified {
		t.Fatalf("empty: %+v %v", empty, err)
	}
	var rows []struct {
		ID        string
		EventID   *string
		RequestID string
		TraceID   string
		Payload   []byte
	}
	if err := db.Raw("SELECT id, event_id, request_id, trace_id, payload FROM audit_ledger WHERE action = 'audit.chain.verification_page' ORDER BY chain_sequence").Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 {
		t.Fatalf("page facts=%d", len(rows))
	}
	seen := map[string]bool{}
	for i, row := range rows {
		if seen[row.ID] || row.ID == "" || row.EventID != nil || row.RequestID != "request" || row.TraceID != "trace" {
			t.Fatalf("attribution/dedup: %+v", row)
		}
		seen[row.ID] = true
		if strings.Contains(string(row.Payload), first.NextCursor) || strings.Contains(string(row.Payload), cfg.SigningKey) {
			t.Fatal("cursor/key persisted")
		}
		var payload map[string]any
		if err := json.Unmarshal(row.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if i < 3 {
			target, ok := payload["target"].(map[string]any)
			if !ok || target["record_hash"] != first.Head.RecordHash || target["chain_sequence"] != float64(3) {
				t.Fatalf("redaction dropped fixed head: %s", row.Payload)
			}
		}
	}
	permission.allow = false
	if page, err := svc.VerifyPage(ctx, domain.AuditVerificationRequest{Cursor: first.NextCursor}); page != nil || auditVerificationAppCode(t, err) != "auth.forbidden" {
		t.Fatalf("revocation: %+v %v", page, err)
	}
	permission.allow = true
	if err := db.Exec("ALTER TABLE audit_ledger DISABLE TRIGGER audit_ledger_append_only").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE audit_ledger SET payload = '{\"n\":999}' WHERE chain_sequence = 3 AND partition_key = 'tenant:actor'").Error; err != nil {
		t.Fatal(err)
	}
	if page, err := svc.VerifyPage(ctx, domain.AuditVerificationRequest{Cursor: first.NextCursor}); page != nil || auditVerificationAppCode(t, err) != "audit.chain_invalid" {
		t.Fatalf("corruption: %+v %v", page, err)
	}
	var failed int64
	if err := db.Raw("SELECT count(*) FROM audit_ledger WHERE action = 'audit.chain.verification_page' AND payload->>'status' = 'audit.chain_invalid' AND payload->'target'->>'record_hash' = ? AND payload->>'source' = 'aero-id' AND payload->>'partition' = 'tenant:actor'", first.Head.RecordHash).Scan(&failed).Error; err != nil || failed != 1 {
		t.Fatalf("failure audit=%d %v", failed, err)
	}
	if err := db.Exec(`CREATE FUNCTION audit_verification_reject() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'verification fixture rejects append'; END $$;
 CREATE TRIGGER audit_verification_reject BEFORE INSERT ON audit_ledger FOR EACH ROW EXECUTE FUNCTION audit_verification_reject()`).Error; err != nil {
		t.Fatal(err)
	}
	for _, req := range []domain.AuditVerificationRequest{{Source: "aero-id", Partition: "empty"}, {Cursor: first.NextCursor}} {
		if page, err := svc.VerifyPage(ctx, req); page != nil || auditVerificationAppCode(t, err) != "audit.ingest_failed" {
			t.Fatalf("page leaked after failed real PG audit: %+v %v", page, err)
		}
	}
	var count int64
	if err := db.Raw("SELECT count(*) FROM audit_ledger WHERE action = 'audit.chain.verification_page'").Scan(&count).Error; err != nil || count != 5 {
		t.Fatalf("failed inserts committed: %d %v", count, err)
	}
}

func TestAuditVerificationPostgresFixedHeadIntegrityAndBudgets(t *testing.T) {
	db := testpg.Start(t)
	testpg.Migrate(t, db, filepath.Join(testpg.RepoRoot(t), "migrations"))
	cfg := repository.AuditLedgerConfig{SigningKey: "verification-public-repo-key-0123456789"}
	ledger := repository.NewAuditLedgerRepository(db, cfg)
	repo, err := repository.NewAuditVerificationRepository(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	scope := domain.AuditVerificationScope{Tenant: "tenant", Actor: "actor", Client: "client", Issuer: "issuer"}
	appendFact := func(tenant, partition string) error {
		return ledger.Append(t.Context(), &domain.AuditFact{Source: "aero-id", SourceRegion: "local", TenantID: tenant, PartitionKey: partition, Action: "seed", OccurredAt: time.Now().UTC(), Payload: map[string]any{"n": int64(9007199254740993)}})
	}
	for range 3 {
		if err := appendFact("tenant", "tenant:p"); err != nil {
			t.Fatal(err)
		}
	}
	first, err := repo.VerifyPage(t.Context(), scope, domain.AuditVerificationRequest{Source: "aero-id", Partition: "p", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if first.Verified || first.Complete || first.Head.ChainSequence != 3 || first.VerifiedCount != 2 {
		t.Fatalf("first: %+v", first)
	}
	done := make(chan error, 1)
	go func() { done <- appendFact("tenant", "tenant:p") }()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	last, err := repo.VerifyPage(t.Context(), scope, domain.AuditVerificationRequest{Cursor: first.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if !last.Verified || !last.Complete || last.Head != first.Head || last.PageCount != 1 || last.VerifiedCount != 3 {
		t.Fatalf("fixed endpoint: %+v", last)
	}
	if err := appendFact("foreign", "tenant:foreign"); err != nil {
		t.Fatal(err)
	}
	foreign, err := repo.VerifyPage(t.Context(), scope, domain.AuditVerificationRequest{Source: "aero-id", Partition: "foreign"})
	if err != nil || !foreign.Empty || foreign.Verified {
		t.Fatalf("explicit tenant SQL: %+v %v", foreign, err)
	}
	if err := db.Exec("ALTER TABLE audit_ledger DISABLE TRIGGER audit_ledger_append_only").Error; err != nil {
		t.Fatal(err)
	}
	for _, mutation := range []struct {
		name, sql string
		want      error
	}{
		{"gap", "DELETE FROM audit_ledger WHERE partition_key = ? AND chain_sequence = 2", repository.ErrAuditVerificationIntegrity},
		{"payload", "UPDATE audit_ledger SET payload = '{\"n\":7}' WHERE partition_key = ? AND chain_sequence = 2", repository.ErrAuditVerificationIntegrity},
		{"previous", "UPDATE audit_ledger SET previous_hash = 'broken' WHERE partition_key = ? AND chain_sequence = 2", repository.ErrAuditVerificationIntegrity},
		{"hmac", "UPDATE audit_ledger SET signature = 'broken' WHERE partition_key = ? AND chain_sequence = 2", repository.ErrAuditVerificationIntegrity},
		{"downgrade", "UPDATE audit_ledger SET signature_version = 0, signature = '' WHERE partition_key = ? AND chain_sequence = 2", repository.ErrAuditVerificationIntegrity},
		{"hash_version", "UPDATE audit_ledger SET hash_version = 3 WHERE partition_key = ? AND chain_sequence = 2", repository.ErrAuditVerificationIntegrity},
		{"signature_version", "UPDATE audit_ledger SET signature_version = 2 WHERE partition_key = ? AND chain_sequence = 2", repository.ErrAuditVerificationIntegrity},
		{"head", "UPDATE audit_ledger SET record_hash = repeat('a',64) WHERE partition_key = ? AND chain_sequence = 3", repository.ErrAuditVerificationIntegrity},
		{"head_deleted", "DELETE FROM audit_ledger WHERE partition_key = ? AND chain_sequence = 3", repository.ErrAuditVerificationIntegrity},
		{"boundary", "DELETE FROM audit_ledger WHERE partition_key = ? AND chain_sequence = 1", repository.ErrAuditVerificationIntegrity},
		{"large_text", "UPDATE audit_ledger SET resource_id = repeat('x',90000) WHERE partition_key = ? AND chain_sequence = 2", repository.ErrAuditVerificationBudget},
		{"large_payload", "UPDATE audit_ledger SET payload = jsonb_build_object('n',repeat('x',70000)) WHERE partition_key = ? AND chain_sequence = 2", repository.ErrAuditVerificationBudget},
	} {
		partition := "tenant:" + mutation.name
		for range 3 {
			if err := appendFact("tenant", partition); err != nil {
				t.Fatal(err)
			}
		}
		first, err := repo.VerifyPage(t.Context(), scope, domain.AuditVerificationRequest{Source: "aero-id", Partition: mutation.name, Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(mutation.sql, partition).Error; err != nil {
			t.Fatal(err)
		}
		if page, err := repo.VerifyPage(t.Context(), scope, domain.AuditVerificationRequest{Cursor: first.NextCursor}); page != nil || !errors.Is(err, mutation.want) {
			t.Fatalf("%s accepted: %+v %v", mutation.name, page, err)
		}
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	if err := tx.Exec("LOCK TABLE audit_ledger IN ACCESS EXCLUSIVE MODE").Error; err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	if page, err := repo.VerifyPage(ctx, scope, domain.AuditVerificationRequest{Source: "aero-id", Partition: "p"}); page != nil || err == nil || time.Since(started) > time.Second {
		t.Fatalf("query deadline: %+v %v", page, err)
	}
}

func TestAuditVerificationPostgresAuthenticatedCursor(t *testing.T) {
	db := testpg.Start(t)
	testpg.Migrate(t, db, filepath.Join(testpg.RepoRoot(t), "migrations"))
	cfg := repository.AuditLedgerConfig{SigningKey: "verification-cursor-key-0123456789"}
	ledger := repository.NewAuditLedgerRepository(db, cfg)
	repo, err := repository.NewAuditVerificationRepository(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	scope := domain.AuditVerificationScope{Tenant: "tenant", Actor: "actor", Client: "client", Issuer: "issuer"}
	for range 5 {
		if err := ledger.Append(t.Context(), &domain.AuditFact{Source: "aero-id", SourceRegion: "local", TenantID: "tenant", PartitionKey: "tenant:p", Action: "seed", OccurredAt: time.Now().UTC(), Payload: map[string]any{}}); err != nil {
			t.Fatal(err)
		}
	}
	first, err := repo.VerifyPage(t.Context(), scope, domain.AuditVerificationRequest{Source: "aero-id", Partition: "p", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	middle, err := repo.VerifyPage(t.Context(), scope, domain.AuditVerificationRequest{Cursor: first.NextCursor})
	if err != nil || middle.Complete || middle.Verified || middle.VerifiedCount != 4 {
		t.Fatalf("middle: %+v %v", middle, err)
	}
	decode := func(raw string) map[string]json.RawMessage {
		t.Helper()
		payload, err := base64.RawURLEncoding.Strict().DecodeString(strings.Split(raw, ".")[0])
		if err != nil {
			t.Fatal(err)
		}
		var state map[string]json.RawMessage
		if err := json.Unmarshal(payload, &state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	original := decode(first.NextCursor)
	continued := decode(middle.NextCursor)
	if string(original["expires"]) != string(continued["expires"]) {
		t.Fatal("expiry renewed")
	}
	last, err := repo.VerifyPage(t.Context(), scope, domain.AuditVerificationRequest{Cursor: middle.NextCursor})
	if err != nil || !last.Verified || last.VerifiedCount != 5 || last.Head != first.Head {
		t.Fatalf("last: %+v %v", last, err)
	}
	for _, other := range []domain.AuditVerificationScope{
		{Tenant: "other", Actor: "actor", Client: "client", Issuer: "issuer"}, {Tenant: "tenant", Actor: "other", Client: "client", Issuer: "issuer"},
		{Tenant: "tenant", Actor: "actor", Client: "other", Issuer: "issuer"}, {Tenant: "tenant", Actor: "actor", Client: "client", Issuer: "other"},
	} {
		if _, err := repo.VerifyPage(t.Context(), other, domain.AuditVerificationRequest{Cursor: first.NextCursor}); !errors.Is(err, repository.ErrAuditVerificationCursor) {
			t.Fatalf("scope: %v", err)
		}
	}
	for _, req := range []domain.AuditVerificationRequest{{Cursor: first.NextCursor, Source: "other", Partition: "p"}, {Cursor: first.NextCursor, Source: "aero-id", Partition: "other"}, {Cursor: first.NextCursor, Limit: 1}, {Cursor: first.NextCursor + "x"}, {Cursor: first.NextCursor + "="}} {
		if _, err := repo.VerifyPage(t.Context(), scope, req); !errors.Is(err, repository.ErrAuditVerificationCursor) {
			t.Fatalf("selector/MAC: %v", err)
		}
	}
	parts := strings.Split(first.NextCursor, ".")
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatal(err)
	}
	signPayload := func(p []byte) string {
		mac := hmac.New(sha256.New, []byte(cfg.SigningKey))
		_, _ = mac.Write([]byte("aero-id/audit-verification-page/cursor/v1\x00"))
		_, _ = mac.Write(p)
		return base64.RawURLEncoding.EncodeToString(p) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	}
	for _, p := range [][]byte{append([]byte(" "), payload...), []byte(strings.Replace(string(payload), `"version":1`, `"version":1,"version":1`, 1)), []byte(strings.Replace(string(payload), `"version":1`, `"version":1,"unknown":1`, 1))} {
		if _, err := repo.VerifyPage(t.Context(), scope, domain.AuditVerificationRequest{Cursor: signPayload(p)}); !errors.Is(err, repository.ErrAuditVerificationCursor) {
			t.Fatalf("canonical: %v", err)
		}
	}
	for field, value := range map[string]json.RawMessage{"version": json.RawMessage(`2`), "expires": json.RawMessage(`0`), "limit": json.RawMessage(`101`), "head": json.RawMessage(`{"id":"bad","chain_sequence":"5","record_hash":"bad","signature_version":2}`), "last": json.RawMessage(`{"id":"bad","chain_sequence":"2","record_hash":"bad","signature_version":0}`)} {
		state := decode(first.NextCursor)
		state[field] = value
		encoded, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		tampered := base64.RawURLEncoding.EncodeToString(encoded) + "." + parts[1]
		if _, err := repo.VerifyPage(t.Context(), scope, domain.AuditVerificationRequest{Cursor: tampered}); !errors.Is(err, repository.ErrAuditVerificationCursor) {
			t.Fatalf("edited %s: %v", field, err)
		}
		// Preserve original canonical field order when testing correctly MACed
		// unsupported versions and expiry, so rejection is not only key ordering.
		edited := []byte(strings.Replace(string(payload), `"`+field+`":`+string(original[field]), `"`+field+`":`+string(value), 1))
		if _, err := repo.VerifyPage(t.Context(), scope, domain.AuditVerificationRequest{Cursor: signPayload(edited)}); !errors.Is(err, repository.ErrAuditVerificationCursor) {
			t.Fatalf("unsupported %s: %v", field, err)
		}
	}
}
