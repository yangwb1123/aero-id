package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash"
)

// auditExportDigest hashes the canonical manifest header followed by its events.
func auditExportDigest(manifest map[string]any) string {
	hasher := sha256.New()
	header, _ := json.Marshal(map[string]any{
		"schema_version": manifest["schema_version"], "type": manifest["type"],
		"job_id": manifest["job_id"], "tenant_id": manifest["tenant_id"], "account_id": manifest["account_id"],
		"generated_at": manifest["generated_at"], "event_count": manifest["event_count"],
	})
	_, _ = hasher.Write(header)
	if err := hashAuditExportEvents(hasher, manifest["events"]); err != nil {
		return exportPlainSHA256(header)
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

func hashAuditExportEvents(hasher hash.Hash, events any) error {
	switch values := events.(type) {
	case []map[string]any:
		return hashAuditExportEventArray(hasher, values)
	case []any:
		return hashAuditExportEventArray(hasher, values)
	default:
		encoded, err := json.Marshal(events)
		_, _ = hasher.Write(encoded)
		return err
	}
}

// The export manifest digests the canonical JSON array. Reuse one event
// buffer so generating or checking that digest needs no second full array.
func hashAuditExportEventArray[T any](hasher hash.Hash, events []T) error {
	if events == nil {
		_, _ = hasher.Write([]byte("null"))
		return nil
	}
	_, _ = hasher.Write([]byte("["))
	var event bytes.Buffer
	encoder := json.NewEncoder(&event)
	for index, value := range events {
		if index > 0 {
			_, _ = hasher.Write([]byte(","))
		}
		event.Reset()
		if err := encoder.Encode(value); err != nil {
			return err
		}
		_, _ = hasher.Write(event.Bytes()[:event.Len()-1]) // Encoder appends a newline.
	}
	_, _ = hasher.Write([]byte("]"))
	return nil
}
