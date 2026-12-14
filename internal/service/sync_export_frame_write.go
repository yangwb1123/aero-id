package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"

	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/storage"
)

func exportPlainSHA256(plain []byte) string {
	digest := sha256.Sum256(plain)
	return hex.EncodeToString(digest[:])
}

func (s *syncJobService) auditExportWrite(ctx context.Context, result map[string]any, data []byte) (syncArtifactWrite, func(), error) {
	artifact := syncArtifactWrite{manifestSHA256: exportPlainSHA256(data), result: result}
	if !s.writeFramedAudit {
		encrypted, err := encryptExport(data, s.exportKey)
		artifact.size, artifact.body = int64(len(encrypted)), bytes.NewReader(encrypted)
		return artifact, func() {}, err
	}
	if _, ok := s.store.(storage.JobArtifactWriter); !ok {
		return syncArtifactWrite{}, nil, errors.New("deterministic artifact writer is required")
	}
	if _, ok := s.repo.(repository.SyncJobRecoveryRepository); !ok {
		return syncArtifactWrite{}, nil, errors.New("artifact checkpoint repository is required")
	}
	size, err := exportFramesEncodedSize(int64(len(data)))
	if err != nil {
		return syncArtifactWrite{}, nil, err
	}
	reader, closeBody := framedExportWriteBody(ctx, s.exportKey, data)
	artifact.body, artifact.size, artifact.codec = reader, size, auditExportFramesV2Codec
	return artifact, closeBody, nil
}

// Closing the pipe reader also unblocks the encoder when admission fails
// before storage has read the first byte.
func framedExportWriteBody(ctx context.Context, key, plain []byte) (io.Reader, func()) {
	reader, writer := io.Pipe()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		err := encodeExportFrames(ctx, writer, bytes.NewReader(plain), key, int64(len(plain)))
		_ = writer.CloseWithError(err)
	}()
	stop := context.AfterFunc(ctx, func() { _ = reader.CloseWithError(ctx.Err()) })
	return reader, func() {
		stop()
		_ = reader.Close()
		<-finished
	}
}
