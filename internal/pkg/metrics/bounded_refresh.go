package metrics

import (
	"fmt"
	"io"
	"strings"
)

// ObserveBoundedRefresh records one aggregate coalescing decision. Only the
// registered connector names and fixed outcomes can create a metric series.
func (r *Registry) ObserveBoundedRefresh(source, outcome string) {
	switch source {
	case "snaplink", "aero-im", "aero-vault":
	default:
		return
	}
	switch outcome {
	case "leader", "follower_confirmed", "follower_unconfirmed", "capacity_bypassed":
		r.control.boundedRefresh.add(source+"|"+outcome, 1)
	}
}

func writeBoundedRefreshMetrics(w io.Writer, counts map[string]uint64) {
	if len(counts) == 0 {
		return
	}
	fmt.Fprintln(w, "# HELP aero_control_bounded_refresh_total Bounded aggregate refresh coalescing decisions by source and outcome.")
	fmt.Fprintln(w, "# TYPE aero_control_bounded_refresh_total counter")
	for _, key := range sortedKeys(counts) {
		source, outcome, _ := strings.Cut(key, "|")
		fmt.Fprintf(w, "aero_control_bounded_refresh_total{source=%q,outcome=%q} %d\n", source, outcome, counts[key])
	}
}
