package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/storage"
)

// SyncExportDownloadOpener gives the HTTP entry point a verified artifact whose
// original storage object need not remain open or reachable during delivery.
type SyncExportDownloadOpener interface {
	OpenExportDownloadWithLimit(context.Context, domain.ID, bool, int64) (*ExportDownload, error)
}

// ExportDownload owns its read body. Close after serving it or on client exit.
type ExportDownload struct {
	key   string
	plain []byte
	size  int64
	spool *exportCiphertextSpool
	keyV2 []byte
}

func (d *ExportDownload) ContentLength() int64 {
	if d.spool == nil {
		return int64(len(d.plain))
	}
	return d.size
}

func (d *ExportDownload) WriteBody(ctx context.Context, dst io.Writer) error {
	if d.spool == nil {
		return writeExportFrame(ctx, dst, d.plain)
	}
	_, err := decodeExportFrames(ctx, dst, d.spool, d.keyV2, d.size)
	return err
}

func (d *ExportDownload) Close() error {
	if d.spool == nil {
		return nil
	}
	return d.spool.Close()
}

func (s *syncJobService) prepareExportArtifact(ctx context.Context, job *domain.SyncJob, stage bool) (*ExportDownload, error) {
	key, _ := job.Result["_storage_key"].(string)
	if key == "" || s.store == nil {
		return nil, apperr.NotFound("export.not_found", "export artifact not found")
	}
	reader, err := s.store.Get(ctx, key)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return nil, apperr.NotFound("export.not_found", "export artifact not found")
		}
		return nil, apperr.Internal("export.read_failed", "failed to read export artifact").Wrap(err)
	}
	defer reader.Close()
	metadata, err := s.loadExportArtifactMetadata(ctx, job)
	if err != nil {
		return nil, err
	}
	if metadata != nil {
		if codec, present := metadata.Continuation[artifactCodecKey]; present {
			if codec != auditExportFramesV2Codec {
				return nil, apperr.Internal("export.invalid_artifact", "export artifact format is invalid")
			}
			return s.prepareFramedExport(ctx, job, key, reader, metadata, stage)
		}
	}
	return s.prepareWholeExport(job, key, reader, metadata)
}

func (s *syncJobService) prepareWholeExport(job *domain.SyncJob, key string,
	reader io.Reader, metadata *repository.ArtifactMetadata) (*ExportDownload, error) {
	var prefix [len(exportArtifactV1Prefix)]byte
	if _, err := io.ReadFull(reader, prefix[:]); err != nil || string(prefix[:]) != exportArtifactV1Prefix {
		return nil, apperr.Internal("export.decrypt_failed", "failed to decrypt export artifact").Wrap(err)
	}
	const overhead = 256
	limit := min(s.maxExport, math.MaxInt64-overhead-1) + overhead
	data, err := io.ReadAll(io.LimitReader(io.MultiReader(bytes.NewReader(prefix[:]), reader), limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, apperr.Internal("export.read_failed", "export artifact is too large").Wrap(err)
	}
	plain, manifest, err := s.decodeExportArtifact(data)
	if err != nil {
		return nil, err
	}
	if err := validateDownloadedArtifact(job, key, len(data), manifest, metadata); err != nil {
		return nil, err
	}
	return &ExportDownload{key: key, plain: plain, size: int64(len(plain))}, nil
}

func (s *syncJobService) prepareFramedExport(ctx context.Context, job *domain.SyncJob, key string,
	reader io.Reader, metadata *repository.ArtifactMetadata, stage bool) (*ExportDownload, error) {
	if err := s.validateFramedAuditExportMetadata(job, key, metadata); err != nil {
		return nil, err
	}
	if !stage {
		_, err := s.verifyFramedAuditExport(ctx, reader, metadata)
		return nil, err
	}
	if s.exportSpools == nil {
		return nil, apperr.Unavailable("export.staging_unavailable", "export download staging is unavailable")
	}
	spool, err := s.exportSpools.Open(metadata.SizeBytes)
	if err != nil {
		return nil, apperr.Unavailable("export.staging_unavailable", "export download staging is unavailable").Wrap(err)
	}
	size, err := s.verifyFramedAuditExport(ctx, io.TeeReader(reader, spool), metadata)
	if err != nil {
		_ = spool.Close()
		return nil, err
	}
	if err := spool.Rewind(); err != nil {
		return nil, apperr.Unavailable("export.staging_unavailable", "export download staging is unavailable").Wrap(err)
	}
	return &ExportDownload{key: key, spool: spool, size: size, keyV2: s.exportKey}, nil
}
