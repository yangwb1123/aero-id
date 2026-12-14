package config

import (
	"strings"
	"testing"
)

func TestBackgroundSummarySourceConfigValidatesTheEffectiveQueryLimit(t *testing.T) {
	for _, tc := range []struct {
		name, limits string
		wantError    bool
	}{
		{"legacy disabled", "{max_concurrency: 1}", false},
		{"allowed explicit partition", "{query_max_concurrency: 2, background_query_max_concurrency: 1}", false},
		{"allowed fallback partition", "{max_concurrency: 4, background_query_max_concurrency: 2}", false},
		{"negative", "{background_query_max_concurrency: -1}", true},
		{"default query exhausted", "{background_query_max_concurrency: 24}", true},
		{"one-slot query exhausted", "{query_max_concurrency: 1, background_query_max_concurrency: 1}", true},
		{"fallback query exhausted", "{max_concurrency: 4, background_query_max_concurrency: 3}", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTemp(t, sample+"\nsources:\n  snaplink: "+tc.limits+"\n"))
			if (err != nil) != tc.wantError || err != nil && !strings.Contains(err.Error(), "sources.snaplink.background_query_max_concurrency") {
				t.Fatalf("Load error = %v, want invalid background setting: %t", err, tc.wantError)
			}
		})
	}
}

func TestBackgroundSummarySourceConfigBindsPerSourceEnvironment(t *testing.T) {
	for _, name := range []string{"SNAPLINK", "AERO_IM", "AERO_VAULT"} {
		t.Setenv("AERO_ID_SOURCES_"+name+"_BACKGROUND_QUERY_MAX_CONCURRENCY", "2")
	}
	cfg, err := Load(writeTemp(t, sample))
	if err != nil {
		t.Fatal(err)
	}
	for name, source := range map[string]SourceEndpointConfig{
		"snaplink": cfg.Sources.Snaplink, "aero-im": cfg.Sources.AeroIM, "aero-vault": cfg.Sources.AeroVault,
	} {
		if source.BackgroundQueryMaxConcurrency != 2 {
			t.Errorf("%s background query slots = %d, want 2", name, source.BackgroundQueryMaxConcurrency)
		}
	}
}
