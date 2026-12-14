package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoadDatasetFreshnessBudgetsPreservesExactDottedIDs(t *testing.T) {
	content := sample + `
account:
  region: west
  dataset_freshness_budgets:
    "snaplink.identity": 1s
    "aero-im.activity_summary": 24h
    "aero-vault.usage": 90s
`
	cfg, err := Load(writeTemp(t, content))
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Account.DatasetFreshnessBudgets
	if cfg.Account.Region != "west" || len(got) != 3 || got["snaplink.identity"] != time.Second ||
		got["aero-im.activity_summary"] != 24*time.Hour || got["aero-vault.usage"] != 90*time.Second {
		t.Fatalf("decoded account budget map = %+v", cfg.Account)
	}
	for _, extra := range []string{"", "\naccount: {dataset_freshness_budgets: {}}\n"} {
		cfg, err := Load(writeTemp(t, sample+extra))
		if err != nil || len(cfg.Account.DatasetFreshnessBudgets) != 0 {
			t.Fatalf("absent or empty budget map: %+v, %v", cfg, err)
		}
	}
}

func TestLoadDatasetFreshnessBudgetsRejectsMalformedScopeAndDuration(t *testing.T) {
	for _, tc := range []struct {
		name, yaml, expected string
	}{
		{"unsupported dataset", `{"future.private-token": 2m}`, "unregistered dataset"},
		{"wrong case", `{"Snaplink.identity": 2m}`, "unregistered dataset"},
		{"whitespace in key", `{"snaplink.identity ": 2m}`, "unregistered dataset"},
		{"nested map", `{snaplink: {identity: 2m}}`, "duration strings"},
		{"list", `["snaplink.identity"]`, "must be a mapping"},
		{"null", `null`, "must be a mapping"},
		{"integer", `{"snaplink.identity": 1000000000}`, "duration strings"},
		{"null duration", `{"snaplink.identity": null}`, "duration strings"},
		{"zero", `{"snaplink.identity": 0s}`, "between 1s and 24h"},
		{"negative", `{"snaplink.identity": -1s}`, "between 1s and 24h"},
		{"subsecond", `{"snaplink.identity": 999ms}`, "between 1s and 24h"},
		{"too long", `{"snaplink.identity": 24h1ns}`, "between 1s and 24h"},
		{"invalid duration", `{"snaplink.identity": private-token}`, "duration strings"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTemp(t, sample+"\naccount:\n  dataset_freshness_budgets: "+tc.yaml+"\n"))
			if err == nil || !strings.Contains(err.Error(), tc.expected) || strings.Contains(err.Error(), "private-token") {
				t.Fatalf("configuration error = %v, expected redacted %s", err, tc.expected)
			}
		})
	}
}
