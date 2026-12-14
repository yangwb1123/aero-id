package service

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strconv"

	"github.com/aero/aero-id/internal/connector"
	"github.com/aero/aero-id/internal/domain"
)

// snapshotDrift compares a local pre-call read with the source's reply.
// It describes observed differences within the reply's coverage.
func snapshotDrift(before []*domain.AccountSnapshot, summary *connector.Summary,
	source connector.Source, requested []domain.AccountDataset) int {
	covered := requested
	if summary.Coverage.Explicit || len(summary.Coverage.Datasets) > 0 {
		covered = make([]domain.AccountDataset, 0, len(requested))
		for _, dataset := range requested {
			if slices.Contains(summary.Coverage.Datasets, dataset) {
				covered = append(covered, dataset)
			}
		}
	}
	previous := snapshotDriftDigests(before, source.String(), covered, false)
	returned := snapshotDriftDigests(summary.Snapshots, source.String(), covered, true)
	drift := 0
	for dataset, digest := range returned {
		if previous[dataset] != digest {
			drift++
		}
		delete(previous, dataset)
	}
	if summaryIsComplete(summary) {
		drift += len(previous)
	}
	return drift
}

func snapshotDriftDigests(rows []*domain.AccountSnapshot, source string, covered []domain.AccountDataset,
	allowUnspecifiedSource bool) map[domain.AccountDataset]string {
	digests := make(map[domain.AccountDataset]string, len(covered))
	for _, snapshot := range rows {
		if snapshot == nil || !slices.Contains(covered, snapshot.Dataset) {
			continue
		}
		if snapshot.Source == source || (allowUnspecifiedSource && snapshot.Source == "") {
			digests[snapshot.Dataset] = snapshotDigest(snapshot)
		}
	}
	return digests
}

func snapshotDigest(snapshot *domain.AccountSnapshot) string {
	value, _ := json.Marshal(struct {
		Status  domain.SnapshotStatus
		Version int64
		Data    map[string]any
	}{snapshot.Status, snapshot.Version, snapshot.Data})
	sum := sha256.Sum256(value)
	return strconv.FormatInt(snapshot.Version, 10) + ":" + string(sum[:])
}
