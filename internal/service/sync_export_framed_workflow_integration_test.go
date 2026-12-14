//go:build integration

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/storage"
)

func TestFramedAuditWorkflowPostgresCurrentReaderAndOneTimeStream(t *testing.T) {
	h := startStandaloneHarness(t)
	svc, job, store, checkpoint := newPostgresFramedAuditWorkflow(t, h)
	ctx := exportOwnerContext(t)
	t.Run("byte limit keeps the verified original available", func(t *testing.T) {
		opened, err := svc.OpenExportDownloadWithLimit(ctx, job.ID, true, 1)
		if opened != nil || requireAppError(t, err).Code != "export.download_limit_exceeded" {
			t.Fatalf("oversized one-time download crossed admission: %+v/%v", opened, err)
		}
		assertPostgresDownloadRetained(t, h, svc, job)
		store.reads = 0
	})
	t.Run("current reader loses direct grant after object open", func(t *testing.T) {
		revoked := false
		store.after = func() { revoked = true }
		defer func() { store.after = nil }()
		svc.executionPermission = capabilityPermissions(func(_ context.Context, actor, permission string) (bool, error) {
			if actor != "actor-1" || actor == job.ActorUID {
				t.Fatal("framed download used the durable initiator instead of the verified reader")
			}
			return !revoked || permission != domain.PermAuditRead, nil
		})
		defer func() { svc.executionPermission = allowAllPermissions{} }()
		opened, err := svc.OpenExportDownload(ctx, job.ID, true)
		if opened != nil || requireAppError(t, err).Code != "export.forbidden" || store.reads != 1 || !revoked {
			t.Fatalf("revoked reader crossed the admission boundary: %+v/%v", opened, err)
		}
		assertPostgresDownloadRetained(t, h, svc, job)
	})
	t.Run("read audit rollback retains original artifact", func(t *testing.T) {
		installDownloadAuditFailure(t, h)
		opened, err := svc.OpenExportDownload(ctx, job.ID, true)
		if opened != nil || requireAppError(t, err).Code != "export.admission_failed" || store.reads != 2 {
			t.Fatalf("failed audit released the framed download: %+v/%v", opened, err)
		}
		assertPostgresDownloadRetained(t, h, svc, job)
	})
	t.Run("committed admission serves same bytes after original deletion", func(t *testing.T) {
		store.reads = 0
		opened, err := svc.OpenExportDownload(ctx, job.ID, true)
		if err != nil || opened == nil || opened.spool == nil || store.reads != 1 {
			t.Fatalf("open verified stream = %+v/%v, GETs %d", opened, err, store.reads)
		}
		t.Cleanup(func() { _ = opened.Close() })
		assertPostgresFramedAuditConsumed(t, h, svc, job, checkpoint.StorageKey)
		var streamed bytes.Buffer
		if err := opened.WriteBody(ctx, &streamed); err != nil || !json.Valid(streamed.Bytes()) ||
			opened.ContentLength() != int64(streamed.Len()) || exportPlainSHA256(streamed.Bytes()) != checkpoint.ManifestSHA256 || store.reads != 1 {
			t.Fatalf("verified stream differed or read original again: %v, GETs %d", err, store.reads)
		}
		again, err := svc.OpenExportDownload(ctx, job.ID, true)
		if again != nil || requireAppError(t, err).Code != "export.not_found" || store.reads != 1 {
			t.Fatalf("one-time artifact remained reachable: %+v/%v, GETs %d", again, err, store.reads)
		}
	})
}

func newPostgresFramedAuditWorkflow(t *testing.T, h *standaloneHarness) (*syncJobService, *domain.SyncJob, *exportDownloadLocalReadProbe, *repository.ArtifactMetadata) {
	t.Helper()
	accounts := repository.NewAccountRepository(h.db, h.repo)
	actor := "framed-export-initiator-" + idgen.NewID().String()
	account, err := accounts.EnsureByIdentity(t.Context(), "tenant-a", "snaplink", actor, actor, "local")
	if err != nil {
		t.Fatal(err)
	}
	directory := repository.NewRegionDirectoryRepository(h.db, h.repo)
	if err := directory.EnsureDirectory(t.Context(), account.TenantID, account.ID, "local", "v1"); err != nil {
		t.Fatal(err)
	}
	jobs := repository.NewSyncJobRepository(h.db, h.repo)
	job := &domain.SyncJob{ID: idgen.NewID(), AccountID: account.ID, ActorUID: actor, TenantID: account.TenantID,
		JobType: domain.SyncJobAuditExport, Status: domain.SyncJobPending, IdempotencyKey: idgen.NewID().String(),
		Request: map[string]any{"datasets": []domain.AccountDataset{}}, Result: map[string]any{}}
	if err := jobs.Create(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	job, err = jobs.Claim(t.Context(), job.ID, "framed-workflow-worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	local := storage.NewLocal(storage.LocalConfig{Root: t.TempDir()})
	svc := NewSyncJobServiceWithOptions(jobs, nil, accounts, nil, nil, local, nil,
		WithSyncJobPermission(allowAllPermissions{}), WithSyncJobExecutionPermission(allowAllPermissions{}),
		WithSyncJobAudit(h.ledger), WithSyncExportConfig("framed-workflow-synthetic-password", 1<<20, time.Hour),
		WithSyncJobAuditLedger(&fakeAuditLedgerRepo{facts: []*domain.AuditFact{auditExportFact(account.TenantID)}})).(*syncJobService)
	setFramedAuditWorkflowOption(t, svc, true, "")
	job, err = svc.executeAuditExport(t.Context(), job)
	if err != nil || job == nil || job.Status != domain.SyncJobCompleted {
		t.Fatalf("framed audit writer = %+v/%v", job, err)
	}
	metadata, err := jobs.(repository.SyncJobArtifactRepository).GetArtifact(t.Context(), job.ID, string(job.JobType))
	if err != nil || metadata == nil || metadata.StorageKey != job.Result["_storage_key"] || metadata.Continuation[artifactCodecKey] != auditExportFramesV2Codec {
		t.Fatalf("durable framed checkpoint = %+v/%v", metadata, err)
	}
	setFramedAuditWorkflowOption(t, svc, false, t.TempDir())
	probe := &exportDownloadLocalReadProbe{FileStorage: local}
	svc.store = probe
	return svc, job, probe, metadata
}

func assertPostgresFramedAuditConsumed(t *testing.T, h *standaloneHarness, svc *syncJobService, original *domain.SyncJob, key string) {
	t.Helper()
	stored, err := svc.repo.Get(t.Context(), original.ID)
	if err != nil || stored.Result["_storage_key"] != nil || stored.Result["expires_at"] != original.Result["expires_at"] || stored.Result["artifact_deleted_at"] == nil {
		t.Fatal("one-time admission lost the original expiry or retained a downloadable pointer", err)
	}
	if _, err := svc.store.Stat(t.Context(), key); !errors.Is(err, storage.ErrNotFound) {
		t.Fatal("one-time admission returned before deleting the original object", err)
	}
	if _, err := svc.repo.(repository.SyncJobArtifactRepository).GetArtifact(t.Context(), original.ID, string(original.JobType)); !errors.Is(err, repository.ErrNotFound) {
		t.Fatal("one-time disposal left a recovery checkpoint after deleting the object", err)
	}
	var actors []string
	if err := h.db.Table("audit_ledger").Where("action = ? AND tenant_id = ? AND resource_id = ?", "audit.export.downloaded", original.TenantID,
		original.ID.String()).Pluck("actor_uid", &actors).Error; err != nil || len(actors) != 1 || actors[0] != "actor-1" {
		t.Fatalf("successful committed download audit actors = %v/%v", actors, err)
	}
}
