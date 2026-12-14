package config

import (
	"strings"
	"testing"
)

func TestExportFramingEnvironmentAndReadOnlyRollout(t *testing.T) {
	t.Setenv("AERO_ID_EXPORT_AUDIT_FRAMED_ARTIFACTS", "false")
	t.Setenv("AERO_ID_EXPORT_CIPHERTEXT_SPOOL_DIRECTORY", "")
	t.Setenv("AERO_ID_EXPORT_ENCRYPTION_KEY", "")
	path := writeTemp(t, sample)
	baseline, err := Load(path)
	if err != nil || baseline.Export.AuditFramedArtifacts || baseline.Export.CiphertextSpoolDirectory != "" {
		t.Fatalf("default export framing changed: %v", err)
	}
	dir := t.TempDir()
	t.Setenv("AERO_ID_EXPORT_CIPHERTEXT_SPOOL_DIRECTORY", dir)
	reader, err := Load(path)
	if err != nil || reader.Export.AuditFramedArtifacts || reader.Export.CiphertextSpoolDirectory != dir {
		t.Fatalf("read-only rollout configuration was not accepted: %v", err)
	}
	t.Setenv("AERO_ID_EXPORT_AUDIT_FRAMED_ARTIFACTS", "true")
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "export.audit_framed_artifacts") {
		t.Fatalf("enabled framing bypassed encryption admission: %v", err)
	}
	t.Setenv("AERO_ID_EXPORT_ENCRYPTION_KEY", "fixture-export-key")
	writer, err := Load(path)
	if err != nil || !writer.Export.AuditFramedArtifacts || writer.Export.CiphertextSpoolDirectory != dir {
		t.Fatalf("writer rollout configuration was not accepted: %v", err)
	}
	t.Setenv("AERO_ID_EXPORT_CIPHERTEXT_SPOOL_DIRECTORY", "relative")
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "export.ciphertext_spool_directory") {
		t.Fatalf("relative scratch path was accepted: %v", err)
	}
}

func TestExportFramingManifestLimitPreservesV1Setting(t *testing.T) {
	cfg := ExportConfig{EncryptionKey: "fixture", CiphertextSpoolDirectory: t.TempDir(), MaxBytes: (1 << 30) + 1}
	if err := ValidateExportConfig(cfg); err != nil {
		t.Fatalf("legacy V1 size configuration was rejected: %v", err)
	}
	cfg.AuditFramedArtifacts = true
	if err := ValidateExportConfig(cfg); err == nil {
		t.Fatal("framed max bytes exceeded the codec ceiling")
	}
	cfg.MaxBytes--
	if err := ValidateExportConfig(cfg); err != nil {
		t.Fatalf("framed upper bound was rejected: %v", err)
	}
}
