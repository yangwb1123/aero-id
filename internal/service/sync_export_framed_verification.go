package service

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"strings"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/repository"
)

const (
	artifactCodecKey         = "_artifact_codec"
	auditExportFramesV2Codec = "audit-export-frames-v2"
)

// validateFramedAuditExportMetadata binds the original checkpoint to the exact job
// and object without accessing object storage or granting download admission.
func (s *syncJobService) validateFramedAuditExportMetadata(job *domain.SyncJob, key string, metadata *repository.ArtifactMetadata) error {
	if !validFramedAuditJob(job, key) {
		return invalidFramedAuditArtifact()
	}
	if metadata == nil {
		return apperr.Unavailable("export.metadata_unavailable", "export artifact metadata is unavailable")
	}
	if metadata.JobID != job.ID || metadata.Kind != string(job.JobType) || metadata.StorageKey != key {
		return framedAuditIntegrityFailure()
	}
	if _, err := s.framedAuditCheckpointDigest(metadata); err != nil {
		return err
	}
	return validateFramedAuditResult(job, key, metadata.Continuation)
}

func validFramedAuditJob(job *domain.SyncJob, key string) bool {
	return job != nil && job.JobType == domain.SyncJobAuditExport && job.ID != (domain.ID{}) &&
		job.AccountID != (domain.ID{}) && strings.TrimSpace(job.TenantID) != "" &&
		key != "" && job.Result["_storage_key"] == key
}

func validateFramedAuditResult(job *domain.SyncJob, key string, continuation map[string]any) error {
	result, ok := continuation["_artifact_result"].(map[string]any)
	if !ok || result["_storage_key"] != key {
		return invalidFramedAuditArtifact()
	}
	if _, err := validateArtifactIdentity(job, result); err != nil {
		return err
	}
	if err := validateArtifactExpiry(job, result); err != nil {
		return err
	}
	digest, _ := result["manifest_digest"].(string)
	if _, valid := parseFramedAuditDigest(digest); !valid || job.Result["manifest_digest"] != digest {
		return framedAuditIntegrityFailure()
	}
	return nil
}

// verifyFramedAuditExport authenticates the exact original bytes without
// decoding the JSON. The scoped server checkpoint fixes the manifest digest
// and expiry. Only a successful terminal and EOF check yields a plaintext size.
func (s *syncJobService) verifyFramedAuditExport(ctx context.Context, source io.Reader, metadata *repository.ArtifactMetadata) (int64, error) {
	expected, err := s.framedAuditCheckpointDigest(metadata)
	if err != nil {
		return 0, err
	}
	if source == nil {
		return 0, apperr.Internal("export.read_failed", "failed to read export artifact")
	}
	hash := sha256.New()
	// One extra byte lets the decoder distinguish EOF from trailing data.
	// A mismatched object cannot make validation read past this exact limit.
	bounded := io.LimitReader(source, metadata.SizeBytes+1)
	plainSize, err := decodeExportFrames(ctx, hash, bounded, s.exportKey, s.maxExport)
	if err != nil {
		return 0, framedAuditDecodeFailure(err)
	}
	encodedSize, err := exportFramesEncodedSize(plainSize)
	if err != nil || encodedSize != metadata.SizeBytes || subtle.ConstantTimeCompare(hash.Sum(nil), expected[:]) != 1 {
		return 0, framedAuditIntegrityFailure()
	}
	return plainSize, nil
}

func (s *syncJobService) framedAuditCheckpointDigest(metadata *repository.ArtifactMetadata) ([sha256.Size]byte, error) {
	var empty [sha256.Size]byte
	if metadata == nil {
		return empty, apperr.Unavailable("export.metadata_unavailable", "export artifact metadata is unavailable")
	}
	if metadata.Kind != string(domain.SyncJobAuditExport) || metadata.Continuation[artifactCodecKey] != auditExportFramesV2Codec {
		return empty, invalidFramedAuditArtifact()
	}
	maximum, err := exportFramesEncodedSize(min(s.maxExport, exportFramesMaxPlainSize))
	minimum, _ := exportFramesEncodedSize(1) // A canonical audit manifest is nonempty.
	if err != nil || metadata.SizeBytes < minimum || metadata.SizeBytes > maximum {
		return empty, framedAuditIntegrityFailure()
	}
	digest, valid := parseFramedAuditDigest(metadata.ManifestSHA256)
	if !valid {
		return empty, framedAuditIntegrityFailure()
	}
	return digest, nil
}

func parseFramedAuditDigest(value string) ([sha256.Size]byte, bool) {
	var digest [sha256.Size]byte
	if len(value) != hex.EncodedLen(len(digest)) || value != strings.ToLower(value) {
		return digest, false
	}
	_, err := hex.Decode(digest[:], []byte(value))
	return digest, err == nil
}

func framedAuditDecodeFailure(err error) error {
	switch {
	case errors.Is(err, errInvalidExportFrames), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, errExportSpoolSize):
		return framedAuditIntegrityFailure().Wrap(err)
	case errors.Is(err, errExportFramesKey):
		return apperr.Internal("export.decrypt_failed", "failed to decrypt export artifact").Wrap(err)
	case errors.Is(err, errExportFramesSize):
		return apperr.Internal("export.read_failed", "export artifact is too large").Wrap(err)
	default:
		return apperr.Internal("export.read_failed", "failed to read export artifact").Wrap(err)
	}
}

func framedAuditIntegrityFailure() *apperr.AppError {
	return apperr.Internal("export.integrity_failed", "export artifact metadata does not match its content")
}

func invalidFramedAuditArtifact() *apperr.AppError {
	return apperr.Internal("export.invalid_artifact", "export artifact is invalid")
}
