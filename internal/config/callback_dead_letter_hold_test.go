package config

import "testing"

func TestCallbackDeadLetterHoldProtectionOptIn(t *testing.T) {
	const flag = "AERO_ID_CALLBACK_PROTECT_HELD_DEAD_LETTERS"
	legacy := writeTemp(t, sample)
	enabled := writeTemp(t, sample+"\ncallback: {protect_held_dead_letters: true}\n")
	for _, tc := range []struct {
		name, path, environment string
		want                    bool
	}{
		{"default off", legacy, "", false},
		{"file enabled", enabled, "", true},
		{"env enables omitted key", legacy, "true", true},
		{"env disables file", enabled, "false", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(flag, tc.environment)
			cfg, err := Load(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Callback.ProtectHeldDeadLetters != tc.want {
				t.Fatalf("hold-aware callback purge = %t, want %t", cfg.Callback.ProtectHeldDeadLetters, tc.want)
			}
		})
	}
	t.Setenv(flag, "invalid")
	if _, err := Load(legacy); err == nil {
		t.Fatal("invalid hold-aware callback purge option was accepted")
	}
}
