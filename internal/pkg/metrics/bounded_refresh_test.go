package metrics

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

func TestBoundedRefreshMetricsSuppressUnknownAndMalformedLabels(t *testing.T) {
	registry := NewRegistry()
	for _, sample := range [][2]string{
		{"", "leader"},
		{"unknown-source", "leader"},
		{" aero-vault", "leader"},
		{"aero-im|leader", "follower_confirmed"},
		{"aero-vault", ""},
		{"snaplink", "actor-request-id"},
		{"aero-im", "follower_confirmed\n"},
		{"aero-vault", "leader|unknown"},
	} {
		registry.ObserveBoundedRefresh(sample[0], sample[1])
	}
	var output bytes.Buffer
	registry.WriteText(&output)
	if strings.Contains(output.String(), "aero_control_bounded_refresh_total") {
		t.Fatal("invalid labels created a metric family")
	}
	registry.ObserveBoundedRefresh("snaplink", "leader")
	registry.ObserveBoundedRefresh("snaplink", "leader")
	registry.ObserveBoundedRefresh("aero-im", "follower_unconfirmed")
	registry.ObserveBoundedRefresh("aero-vault", "follower_confirmed")
	registry.ObserveBoundedRefresh("aero-vault", "capacity_bypassed")
	output.Reset()
	registry.WriteText(&output)
	var samples []string
	for line := range strings.SplitSeq(output.String(), "\n") {
		if strings.HasPrefix(line, "aero_control_bounded_refresh_total{") {
			samples = append(samples, line)
		}
	}
	want := []string{
		`aero_control_bounded_refresh_total{source="aero-im",outcome="follower_unconfirmed"} 1`,
		`aero_control_bounded_refresh_total{source="aero-vault",outcome="capacity_bypassed"} 1`,
		`aero_control_bounded_refresh_total{source="aero-vault",outcome="follower_confirmed"} 1`,
		`aero_control_bounded_refresh_total{source="snaplink",outcome="leader"} 2`,
	}
	if !slices.Equal(samples, want) {
		t.Fatalf("bounded samples = %v, want %v", samples, want)
	}
}
