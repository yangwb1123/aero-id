package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"math"
	"testing"
)

func TestAuditExportEventDigestMatchesWholeCanonicalJSONArray(t *testing.T) {
	events := []map[string]any{
		{"payload": map[string]any{"text": "<中文>\n", "v": json.Number("9007199254740999")}, "record_hash": "a"},
		{"payload": []any{"\u2028", true, nil, -10}, "record_hash": "b"},
	}
	var raw []any
	encoded, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	if err := decoder.Decode(&raw); err != nil {
		t.Fatal(err)
	}
	for _, value := range []any{events, raw, []map[string]any{}, []map[string]any(nil), []any{}, []any(nil), nil} {
		canonical, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		want := sha256.Sum256(canonical)
		got := sha256.New()
		if err := hashAuditExportEvents(got, value); err != nil || !bytes.Equal(got.Sum(nil), want[:]) {
			t.Fatalf("digest differed from canonical bytes %s: %v", canonical, err)
		}
	}
}

func TestAuditExportDigestRetainsHeaderResultWhenEventEncodingFails(t *testing.T) {
	manifest := map[string]any{"type": "audit_export", "events": []any{map[string]any{"event": "first"}, math.NaN()}}
	want := auditExportDigest(map[string]any{"type": "audit_export", "events": math.NaN()})
	if got := auditExportDigest(manifest); got != want {
		t.Fatalf("partially formatted events entered the digest: %s versus %s", got, want)
	}
}
