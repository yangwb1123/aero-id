package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/storage"
)

const framedWorkflowPrivateCursor = "original-private-audit-continuation"

func TestFramedAuditWorkflowCheckpointBeforeObjectBody(t *testing.T) {
	for _, framed := range []bool{false, true} {
		name := "legacy"
		if framed {
			name = "framed"
		}
		t.Run(name, func(t *testing.T) {
			fixture := newFramedAuditWorkflow(t, framed)
			generated, manifest, plain := fixture.manifest(t)
			wantSize := int64(len(plain) + len(exportArtifactV1Prefix) + 12 + 16)
			wantMarker := ""
			wantMagic := exportArtifactV1Prefix
			if framed {
				var err error
				wantSize, err = exportFramesEncodedSize(int64(len(plain)))
				if err != nil {
					t.Fatal(err)
				}
				wantMarker, wantMagic = auditExportFramesV2Codec, exportFramesMagic
			}
			observed := false
			wantDigest, _ := manifest["manifest_digest"].(string)
			fixture.store.beforePut = func(key string) {
				observed = true
				fixture.assertOriginalCheckpoint(t, key, plain, wantSize, wantMarker, wantDigest, generated.Add(fixture.writer.exportTTL))
			}
			job, err := fixture.writer.writeAuditExportArtifact(t.Context(), fixture.job, manifest, generated)
			if err != nil || job == nil || job.Status != domain.SyncJobCompleted || !observed || fixture.store.puts != 1 {
				t.Fatalf("write result = %+v/%v, checkpoint observed %t, puts %d", job, err, observed, fixture.store.puts)
			}
			wire := fixture.store.objects[fixture.repo.metadata.StorageKey]
			if int64(len(wire)) != wantSize || !bytes.HasPrefix(wire, []byte(wantMagic)) {
				t.Fatalf("stored size or encoding changed for %s: %d", name, len(wire))
			}
			reader, _ := fixture.newReader(t)
			downloaded, err := reader.DownloadExport(exportOwnerContext(t), job.ID, false)
			if err != nil || !bytes.Equal(downloaded, plain) || bytes.Contains(downloaded, []byte(framedWorkflowPrivateCursor)) {
				t.Fatalf("%s download changed original JSON or exposed a private cursor: %v", name, err)
			}
		})
	}
	t.Run("uncertain checkpoint never opens the object writer", func(t *testing.T) {
		fixture := newFramedAuditWorkflow(t, true)
		generated, manifest, _ := fixture.manifest(t)
		fixture.repo.checkpointErr = errors.New("synthetic lost checkpoint acknowledgement")
		job, err := fixture.writer.writeAuditExportArtifact(t.Context(), fixture.job, manifest, generated)
		if err != nil || job == nil || job.Status != domain.SyncJobUnknown || job.ErrorCode != "audit_export.artifact_checkpoint_unknown" ||
			fixture.store.puts != 0 || len(fixture.store.objects) != 0 || fixture.repo.metadata == nil {
			t.Fatalf("uncertain checkpoint started an object write: %+v/%v, puts %d", job, err, fixture.store.puts)
		}
	})
}

func TestFramedAuditWorkflowRecoversOriginalCheckpoint(t *testing.T) {
	for _, scenario := range []string{"lost acknowledgement", "crash after object write"} {
		t.Run(scenario, func(t *testing.T) {
			fixture := newFramedAuditWorkflow(t, true)
			generated, manifest, plain := fixture.manifest(t)
			wantStatus := domain.SyncJobCompleted
			if scenario == "lost acknowledgement" {
				fixture.store.writeErr = errors.New("synthetic lost object acknowledgement")
				wantStatus = domain.SyncJobUnknown
			}
			job, err := fixture.writer.writeAuditExportArtifact(t.Context(), fixture.job, manifest, generated)
			if err != nil || job == nil || job.Status != wantStatus || fixture.store.puts != 1 {
				t.Fatalf("write result = %+v/%v, puts %d", job, err, fixture.store.puts)
			}
			checkpoint := fixture.repo.metadata
			crashed := *job
			crashed.Status, crashed.Result = domain.SyncJobUnknown, nil
			crashed.LeaseKind, crashed.LeaseOwner = "reconcile", idgen.NewID().String()
			fixture.repo.SeedJob(&crashed)
			fixture.store.writeErr = nil
			setFramedAuditWorkflowOption(t, fixture.writer, false, "")
			recovered, err := fixture.writer.executeAuditExport(t.Context(), &crashed)
			if err != nil || recovered == nil || recovered.Status != domain.SyncJobCompleted || fixture.store.puts != 1 || fixture.repo.metadata != checkpoint {
				t.Fatalf("recovery = %+v/%v, puts %d", recovered, err, fixture.store.puts)
			}
			if !slices.Equal(fixture.store.readKeys, []string{checkpoint.StorageKey}) || recovered.Result["_storage_key"] != checkpoint.StorageKey ||
				recovered.Result["manifest_digest"] != manifest["manifest_digest"] || recovered.Result["expires_at"] != manifest["expires_at"] {
				t.Fatal("recovery did not retain the original key, digest and expiry")
			}
			if cursor, ok := auditExportContinuationCursor(recovered); !ok || cursor != framedWorkflowPrivateCursor {
				t.Fatal("recovery lost the original private continuation")
			}
			reader, _ := fixture.newReader(t)
			downloaded, err := reader.DownloadExport(exportOwnerContext(t), recovered.ID, false)
			if err != nil || !bytes.Equal(downloaded, plain) || bytes.Contains(downloaded, []byte(framedWorkflowPrivateCursor)) {
				t.Fatalf("original checkpoint did not recover exact public bytes: %v", err)
			}
		})
	}
}

func TestFramedAuditWorkflowDownloadAdmission(t *testing.T) {
	t.Run("tampered final frame", func(t *testing.T) {
		fixture := newFramedAuditWorkflow(t, true)
		job := fixture.execute(t)
		wire := fixture.store.objects[fixture.repo.metadata.StorageKey]
		wire[len(wire)-1] ^= 1
		reader, audit := fixture.newReader(t)
		opened, err := reader.OpenExportDownload(exportOwnerContext(t), job.ID, true)
		if opened != nil || requireAppError(t, err).Code != "export.integrity_failed" {
			t.Fatalf("damaged artifact admitted = %+v/%v", opened, err)
		}
		fixture.assertDownloadRetained(t, job, audit)
	})
	t.Run("current read grant revoked at EOF", func(t *testing.T) {
		fixture := newFramedAuditWorkflow(t, true)
		job := fixture.execute(t)
		reader, audit := fixture.newReader(t)
		revoked := false
		fixture.store.afterEOF = func() { revoked = true }
		var grants []string
		reader.executionPermission = capabilityPermissions(func(_ context.Context, actor, permission string) (bool, error) {
			if actor != "actor-1" {
				t.Fatalf("verified reader grant checked for %q", actor)
			}
			grants = append(grants, permission)
			return !revoked || permission != domain.PermAuditRead, nil
		})
		opened, err := reader.OpenExportDownload(exportOwnerContext(t), job.ID, true)
		if opened != nil || requireAppError(t, err).Code != "export.forbidden" || !revoked ||
			!slices.Equal(grants, []string{domain.PermAuditExport, domain.PermAuditRead, domain.PermAuditExport, domain.PermAuditRead}) {
			t.Fatalf("revoked reader admitted = %+v/%v, checks %v, EOF %t", opened, err, grants, revoked)
		}
		fixture.assertDownloadRetained(t, job, audit)
	})
	t.Run("one-time stream serves only staged ciphertext after deletion", func(t *testing.T) {
		fixture := newFramedAuditWorkflow(t, true)
		job := fixture.execute(t)
		reader, audit := fixture.newReader(t)
		ctx := exportOwnerContext(t)
		legacy, err := reader.DownloadExport(ctx, job.ID, false)
		if err != nil || !json.Valid(legacy) || audit.records != 1 {
			t.Fatalf("legacy byte download = %v, audits %d", err, audit.records)
		}
		fixture.store.readKeys = nil
		audit.records = 0
		opened, err := reader.OpenExportDownload(ctx, job.ID, true)
		if err != nil || opened == nil || opened.spool == nil || opened.ContentLength() != int64(len(legacy)) {
			t.Fatalf("one-time open = %+v/%v", opened, err)
		}
		t.Cleanup(func() { _ = opened.Close() })
		key := fixture.repo.metadata.StorageKey
		if _, stored := fixture.store.objects[key]; stored || !slices.Equal(fixture.store.deletedKeys, []string{key}) || audit.records != 1 {
			t.Fatal("one-time open returned before audit and original object deletion")
		}
		var streamed bytes.Buffer
		if err := opened.WriteBody(ctx, &streamed); err != nil || !bytes.Equal(streamed.Bytes(), legacy) ||
			!slices.Equal(fixture.store.readKeys, []string{key}) {
			t.Fatalf("stream differs from legacy download or used a second remote read: %v, %v", err, fixture.store.readKeys)
		}
		assertEmptySpoolDirectory(t, fixture.spoolDirectory)
	})
}

type framedAuditWorkflow struct {
	writer         *syncJobService
	job            *domain.SyncJob
	repo           *artifactRecoveryFixture
	store          *framedAuditWorkflowStore
	spoolDirectory string
}

func newFramedAuditWorkflow(t *testing.T, write bool) *framedAuditWorkflow {
	t.Helper()
	writer := newAuditExportService([]*domain.AuditFact{auditExportFact("tenant-a")}, nil)
	job := &domain.SyncJob{ID: idgen.NewID(), AccountID: idgen.NewID(), ActorUID: "original-initiator", TenantID: "tenant-a",
		JobType: domain.SyncJobAuditExport, Status: domain.SyncJobRunning, LeaseOwner: idgen.NewID().String()}
	repo := &artifactRecoveryFixture{minimalSyncJobRepo: writer.repo.(*minimalSyncJobRepo)}
	repo.SeedJob(job)
	store := &framedAuditWorkflowStore{jobArtifactFixture: &jobArtifactFixture{
		memoryStore: &memoryStore{objects: make(map[string][]byte)}, repo: repo,
	}}
	writer.repo, writer.store = repo, store
	setFramedAuditWorkflowOption(t, writer, write, "")
	return &framedAuditWorkflow{writer: writer, job: job, repo: repo, store: store, spoolDirectory: t.TempDir()}
}

func setFramedAuditWorkflowOption(t *testing.T, svc *syncJobService, write bool, directory string) {
	t.Helper()
	option, err := WithAuditExportFraming(write, directory, svc.maxExport)
	if err != nil {
		t.Fatal(err)
	}
	option(svc)
}

func (f *framedAuditWorkflow) execute(t *testing.T) *domain.SyncJob {
	t.Helper()
	job, err := f.writer.executeAuditExport(t.Context(), f.job)
	if err != nil || job == nil || job.Status != domain.SyncJobCompleted || f.repo.metadata == nil || f.repo.metadata.Continuation[artifactCodecKey] != auditExportFramesV2Codec {
		t.Fatalf("audit export did not create a framed artifact: %+v/%v", job, err)
	}
	return job
}

func (f *framedAuditWorkflow) newReader(t *testing.T) (*syncJobService, *auditRecordSpy) {
	t.Helper()
	reader := newAuditExportService(nil, f.store)
	audit := &auditRecordSpy{}
	reader.repo, reader.audit, reader.permission = f.repo, audit, allowAllPermissions{}
	setFramedAuditWorkflowOption(t, reader, false, f.spoolDirectory)
	if reader.writeFramedAudit || reader.exportSpools == nil {
		t.Fatal("reader must have private staging with framed writing disabled")
	}
	return reader, audit
}

func (f *framedAuditWorkflow) manifest(t *testing.T) (time.Time, map[string]any, []byte) {
	t.Helper()
	generated := time.Now().UTC().Truncate(time.Microsecond)
	manifest := map[string]any{"schema_version": 1, "type": "audit_export", "job_id": f.job.ID.String(), "tenant_id": f.job.TenantID,
		"account_id": f.job.AccountID.String(), "generated_at": generated, "event_count": 1, "events": []any{"synthetic audit fact"},
		"truncated": true, "continuation_job_id": f.job.ID.String(), auditExportContinuationCursorKey: framedWorkflowPrivateCursor}
	manifest["manifest_digest"] = auditExportDigest(manifest)
	public := maps.Clone(manifest)
	delete(public, auditExportContinuationCursorKey)
	public["download_url"] = "/v1/sync/jobs/" + f.job.ID.String() + "/export/download"
	public["expires_at"] = generated.Add(f.writer.exportTTL)
	plain, err := json.Marshal(public)
	if err != nil {
		t.Fatal(err)
	}
	return generated, manifest, plain
}

func (f *framedAuditWorkflow) assertOriginalCheckpoint(t *testing.T, key string, plain []byte, size int64, marker, manifestDigest string, expires time.Time) {
	t.Helper()
	metadata := f.repo.metadata
	digest := sha256.Sum256(plain)
	if metadata == nil || metadata.StorageKey != key || metadata.JobID != f.job.ID || metadata.Kind != string(f.job.JobType) ||
		metadata.SizeBytes != size || metadata.ManifestSHA256 != hex.EncodeToString(digest[:]) {
		t.Fatalf("object writer entered before exact original checkpoint: %+v", metadata)
	}
	codec, present := metadata.Continuation[artifactCodecKey]
	if (marker == "" && present) || (marker != "" && codec != marker) {
		t.Fatalf("checkpoint marker = %#v, want %q", codec, marker)
	}
	result, _ := metadata.Continuation["_artifact_result"].(map[string]any)
	if manifestDigest == "" || result["expires_at"] != expires || result["_storage_key"] != key || result["manifest_digest"] != manifestDigest ||
		metadata.Continuation[auditExportContinuationCursorKey] != framedWorkflowPrivateCursor {
		t.Fatal("checkpoint omitted the original expiry, digest or private continuation")
	}
}

func (f *framedAuditWorkflow) assertDownloadRetained(t *testing.T, original *domain.SyncJob, audit *auditRecordSpy) {
	t.Helper()
	stored, err := f.repo.Get(t.Context(), original.ID)
	key := f.repo.metadata.StorageKey
	if err != nil || stored.Result["_storage_key"] != key || len(f.store.objects[key]) == 0 ||
		audit.records != 0 || len(f.store.deletedKeys) != 0 || !slices.Equal(f.store.readKeys, []string{key}) {
		t.Fatal("unadmitted download consumed its pointer, object or audit", err)
	}
	assertEmptySpoolDirectory(t, f.spoolDirectory)
}

type framedAuditWorkflowStore struct {
	*jobArtifactFixture
	beforePut             func(string)
	afterEOF              func()
	readKeys, deletedKeys []string
}

func (s *framedAuditWorkflowStore) PutJobArtifact(ctx context.Context, owner string, jobID domain.ID, kind string, reader io.Reader) (string, int64, error) {
	if s.beforePut != nil {
		key, err := storage.JobArtifactKey(owner, jobID, kind)
		if err != nil {
			return "", 0, err
		}
		s.beforePut(key)
	}
	return s.jobArtifactFixture.PutJobArtifact(ctx, owner, jobID, kind, reader)
}

func (s *framedAuditWorkflowStore) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	s.readKeys = append(s.readKeys, key)
	body, err := s.memoryStore.Get(ctx, key)
	if err != nil || s.afterEOF == nil {
		return body, err
	}
	return &framedAuditWorkflowEOF{ReadCloser: body, after: s.afterEOF}, nil
}

func (s *framedAuditWorkflowStore) Delete(ctx context.Context, key string) error {
	s.deletedKeys = append(s.deletedKeys, key)
	return s.memoryStore.Delete(ctx, key)
}

type framedAuditWorkflowEOF struct {
	io.ReadCloser
	after func()
}

func (r *framedAuditWorkflowEOF) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if r.after != nil && errors.Is(err, io.EOF) {
		r.after()
		r.after = nil
	}
	return n, err
}
