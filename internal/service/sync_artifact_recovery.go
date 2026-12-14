package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/storage"
)

type artifactCheckpointError struct{ cause error }

func (e *artifactCheckpointError) Error() string { return "artifact metadata checkpoint failed" }
func (e *artifactCheckpointError) Unwrap() error { return e.cause }

type syncArtifactWrite struct {
	body           io.Reader
	size           int64
	manifestSHA256 string
	result         map[string]any
	codec          string
}

func (s *syncJobService) putSyncArtifact(ctx context.Context, job *domain.SyncJob, kind string,
	artifact syncArtifactWrite, legacyName string) (string, int64, error) {
	preparedKey, err := s.prepareJobArtifact(ctx, job, kind, artifact)
	if err != nil {
		return preparedKey, 0, &artifactCheckpointError{cause: err}
	}
	if err := s.checkSyncExecution(ctx, job, false); err != nil {
		return preparedKey, 0, err
	}
	key, size, err := s.writeJobArtifact(ctx, job, kind, artifact.body, legacyName)
	if err != nil {
		if preparedKey != "" {
			return preparedKey, 0, &artifactCheckpointError{cause: err}
		}
		return key, size, err
	}
	if err := validateJobArtifactKey(job, kind, key, s.store); err != nil {
		return preparedKey, size, &artifactCheckpointError{cause: err}
	}
	if size != artifact.size {
		return key, size, &artifactCheckpointError{cause: errors.New("artifact writer size mismatch")}
	}
	if preparedKey == "" {
		if recovery, ok := s.repo.(repository.SyncJobRecoveryRepository); ok {
			if err := s.checkpointJobArtifact(ctx, recovery, job, kind, key, artifact); err != nil {
				return key, size, &artifactCheckpointError{cause: err}
			}
		}
	}
	return key, size, nil
}

func (s *syncJobService) writeJobArtifact(ctx context.Context, job *domain.SyncJob, kind string,
	body io.Reader, legacyName string) (string, int64, error) {
	if writer, ok := s.store.(storage.JobArtifactWriter); ok {
		// The claim token, not the stable actor UID, is part of the object
		// namespace. A stale attempt can at worst leave an orphan; it cannot
		// overwrite the replacement attempt's artifact.
		return writer.PutJobArtifact(ctx, job.LeaseOwner, job.ID, kind, body)
	}
	// Compatibility backends retain the old Put seam. Production Local and S3
	// implement JobArtifactWriter and therefore use the deterministic key.
	return s.store.Put(ctx, job.ActorUID, legacyName, body)
}

func validateJobArtifactKey(job *domain.SyncJob, kind, key string, store storage.FileStorage) error {
	if _, ok := store.(storage.JobArtifactWriter); !ok {
		return nil
	}
	expected, err := storage.JobArtifactKey(job.LeaseOwner, job.ID, kind)
	if err != nil || key != expected {
		return fmt.Errorf("artifact writer returned an invalid job key")
	}
	return nil
}

func (s *syncJobService) checkpointJobArtifact(ctx context.Context, recovery repository.SyncJobRecoveryRepository,
	job *domain.SyncJob, kind, key string, artifact syncArtifactWrite) error {
	continuation := make(map[string]any)
	for name, value := range artifact.result {
		if len(name) > 0 && name[0] == '_' {
			continuation[name] = value
		}
	}
	result := artifactResultMetadata(job.JobType, artifact.result)
	result["_storage_key"] = key
	continuation["_artifact_result"] = result
	if artifact.codec != "" {
		continuation[artifactCodecKey] = artifact.codec
	}
	persistCtx, cancel := syncPersistenceContext(ctx)
	defer cancel()
	return recovery.CheckpointArtifact(syncRecoveryContext(persistCtx, job.LeaseOwner), repository.ArtifactCheckpoint{
		JobID: job.ID, Kind: kind, Worker: job.LeaseOwner, StorageKey: key,
		ManifestSHA256: artifact.manifestSHA256, SizeBytes: artifact.size, Continuation: continuation,
	})
}

func validateDownloadedArtifact(job *domain.SyncJob, key string,
	size int, manifest map[string]any, metadata *repository.ArtifactMetadata) error {
	expectedType, err := validateArtifactIdentity(job, manifest)
	if err != nil {
		return err
	}
	if err := validateArtifactExpiry(job, manifest); err != nil {
		return err
	}
	if job.JobType == domain.SyncJobAuditExport {
		if err := validateAuditArtifactManifest(manifest); err != nil {
			return err
		}
	} else if err := validateAccountArtifactManifest(job, manifest); err != nil {
		return err
	}
	if metadata != nil && !artifactMetadataMatches(metadata, job, expectedType, key, size, manifest) {
		return apperr.Internal("export.integrity_failed", "export artifact metadata does not match its content")
	}
	return nil
}

func validateArtifactIdentity(job *domain.SyncJob, manifest map[string]any) (string, error) {
	if job == nil || manifest == nil {
		return "", apperr.Internal("export.invalid_artifact", "export artifact is invalid")
	}
	expectedType, err := expectedArtifactType(job.JobType)
	if err != nil {
		return "", err
	}
	accountMatches := job.AccountID == (domain.ID{}) || manifest["account_id"] == job.AccountID.String()
	jobMatches := job.ID == (domain.ID{}) || manifest["job_id"] == job.ID.String()
	if manifest["type"] != expectedType || manifest["tenant_id"] != job.TenantID || !accountMatches || !jobMatches {
		return "", apperr.Internal("export.invalid_artifact", "export artifact identity does not match its job")
	}
	return expectedType, nil
}

func expectedArtifactType(jobType domain.SyncJobType) (string, error) {
	if jobType != domain.SyncJobExport && jobType != domain.SyncJobAuditExport {
		return "", apperr.Internal("export.invalid_artifact", "export artifact type is invalid")
	}
	return string(jobType), nil
}

func validateArtifactExpiry(job *domain.SyncJob, manifest map[string]any) error {
	expires, artifactOK := exportExpiry(manifest["expires_at"])
	jobExpires, jobOK := exportExpiry(job.Result["expires_at"])
	if !artifactOK || !jobOK || !expires.Equal(jobExpires) || !time.Now().UTC().Before(expires) {
		return apperr.Internal("export.invalid_artifact", "export artifact expiry is invalid")
	}
	return nil
}

func validateAuditArtifactManifest(manifest map[string]any) error {
	digest, valid := manifest["manifest_digest"].(string)
	if !valid || len(digest) != sha256.Size*2 || digest != auditExportDigest(manifest) {
		return apperr.Internal("audit_export.integrity_failed", "audit export manifest integrity check failed")
	}
	return nil
}

func (s *syncJobService) loadExportArtifactMetadata(ctx context.Context, job *domain.SyncJob) (*repository.ArtifactMetadata, error) {
	recovery, ok := s.repo.(repository.SyncJobArtifactRepository)
	if !ok {
		return nil, nil
	}
	metadata, err := recovery.GetArtifact(ctx, job.ID, string(job.JobType))
	if err != nil && !errors.Is(err, repository.ErrNotFound) {
		return nil, apperr.Internal("export.metadata_read_failed", "export artifact metadata is unavailable").Wrap(err)
	}
	if err != nil || metadata == nil {
		return nil, apperr.Unavailable("export.metadata_unavailable", "export artifact metadata is unavailable")
	}
	return metadata, nil
}

func artifactMetadataMatches(metadata *repository.ArtifactMetadata, job *domain.SyncJob, kind, key string,
	size int, manifest map[string]any) bool {
	return metadata.JobID == job.ID && metadata.Kind == kind && metadata.StorageKey == key && metadata.SizeBytes == int64(size) &&
		metadata.ManifestSHA256 == artifactManifestDigest(manifest)
}

func artifactManifestDigest(manifest map[string]any) string {
	filtered := make(map[string]any, len(manifest))
	for key, value := range manifest {
		if key != "_storage_key" {
			filtered[key] = value
		}
	}
	data, _ := json.Marshal(filtered)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
