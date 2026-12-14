package app

import (
	"github.com/aero/aero-id/internal/config"
	"github.com/aero/aero-id/internal/service"
)

// PreflightAuditExportFraming probes configured API scratch using the same
// path and anonymous-file checks as server startup.
func PreflightAuditExportFraming(cfg *config.Config) error {
	_, err := auditExportFramingOption(cfg)
	return err
}

func auditExportFramingOption(cfg *config.Config) (service.SyncJobOption, error) {
	if err := config.ValidateExportConfig(cfg.Export); err != nil {
		return nil, err
	}
	directory := cfg.Export.CiphertextSpoolDirectory
	if !servesBusinessAPI(cfg) {
		directory = ""
	}
	return service.WithAuditExportFraming(cfg.Export.AuditFramedArtifacts, directory, cfg.Export.MaxBytes)
}
