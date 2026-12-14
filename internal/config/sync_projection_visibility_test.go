package config

import "testing"

func TestSyncProjectionVisibilityIsOptIn(t *testing.T) {
	const flag = "AERO_ID_ACCOUNT_SYNC_PROJECTION_VISIBILITY"
	t.Setenv(flag, "")
	legacyPath := writeTemp(t, sample)
	cfg, err := Load(legacyPath)
	if err != nil || cfg.Account.SyncProjectionVisibility {
		t.Fatalf("legacy config must leave local projection visibility disabled: %v", err)
	}
	enabledPath := writeTemp(t, sample+"\naccount: {sync_projection_visibility: true}\n")
	cfg, err = Load(enabledPath)
	if err != nil || !cfg.Account.SyncProjectionVisibility {
		t.Fatalf("file opt-in was not applied: %v", err)
	}
	t.Setenv(flag, "true")
	cfg, err = Load(legacyPath)
	if err != nil || !cfg.Account.SyncProjectionVisibility {
		t.Fatalf("env opt-in requires an existing file key: %v", err)
	}
	t.Setenv(flag, "false")
	cfg, err = Load(enabledPath)
	if err != nil || cfg.Account.SyncProjectionVisibility {
		t.Fatalf("env opt-out did not override YAML: %v", err)
	}
}
