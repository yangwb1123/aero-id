package service

import (
	"context"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
)

func (s *syncJobService) BeginDrain() {
	s.commandsDraining.Store(true)
}

func (s *syncJobService) ensureSyncCommandsAccepting() error {
	if s.commandsDraining.Load() {
		return apperr.Unavailable("sync.draining", "sync commands are draining")
	}
	return nil
}

func (s *syncJobService) checkSyncInlineClaim(ctx context.Context, id domain.ID) error {
	if err := requireHomeRegion(ctx, s.accountRepo, id, s.region); err != nil {
		return err
	}
	return s.ensureSyncCommandsAccepting()
}
