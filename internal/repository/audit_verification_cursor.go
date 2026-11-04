package repository

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/idgen"
)

const auditVerificationCursorTTL = 15 * time.Minute
const auditVerificationCursorPurpose = "aero-id/audit-verification-page/cursor/v1\x00"

type auditVerificationCursor struct {
	Version   int                           `json:"version"`
	Scope     domain.AuditVerificationScope `json:"scope"`
	Source    string                        `json:"source"`
	Partition string                        `json:"partition"`
	Head      domain.AuditVerificationHead  `json:"head"`
	Last      domain.AuditVerificationHead  `json:"last"`
	Limit     int                           `json:"limit"`
	Expires   int64                         `json:"expires"`
}

func auditVerificationMAC(key, payload []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(auditVerificationCursorPurpose))
	_, _ = mac.Write(payload)
	return mac.Sum(nil)
}

func encodeAuditVerificationCursor(key []byte, state auditVerificationCursor) (string, error) {
	payload, err := json.Marshal(state)
	if err != nil || len(key) == 0 {
		return "", ErrAuditVerificationUnavailable
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(auditVerificationMAC(key, payload))
	if len(encoded) > domain.AuditVerificationMaxCursorBytes {
		return "", ErrAuditVerificationBudget
	}
	return encoded, nil
}

func decodeAuditVerificationCursor(key []byte, raw string, scope domain.AuditVerificationScope, now time.Time) (auditVerificationCursor, error) {
	var state auditVerificationCursor
	if len(raw) > domain.AuditVerificationMaxCursorBytes || len(key) == 0 {
		return state, ErrAuditVerificationCursor
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 2 {
		return state, ErrAuditVerificationCursor
	}
	payload, err := decodeAuditVerificationBase64(parts[0])
	if err != nil {
		return state, err
	}
	signature, err := decodeAuditVerificationBase64(parts[1])
	if err != nil {
		return state, err
	}
	if !hmac.Equal(signature, auditVerificationMAC(key, payload)) {
		return state, ErrAuditVerificationCursor
	}
	state, err = parseAuditVerificationCursor(payload)
	if err != nil {
		return state, err
	}
	if !validAuditVerificationCursor(state, scope, now) {
		return state, ErrAuditVerificationCursor
	}
	return state, nil
}

func parseAuditVerificationCursor(payload []byte) (auditVerificationCursor, error) {
	var state auditVerificationCursor
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return state, ErrAuditVerificationCursor
	}
	canonical, err := json.Marshal(state)
	if err != nil || !bytes.Equal(canonical, payload) {
		return state, ErrAuditVerificationCursor
	}
	return state, nil
}

func decodeAuditVerificationBase64(value string) ([]byte, error) {
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil || base64.RawURLEncoding.EncodeToString(decoded) != value {
		return nil, ErrAuditVerificationCursor
	}
	return decoded, nil
}

func validAuditVerificationCursor(s auditVerificationCursor, scope domain.AuditVerificationScope, now time.Time) bool {
	if !validAuditVerificationCursorBinding(s, scope, now) {
		return false
	}
	if !validAuditVerificationHead(s.Head) || !validAuditVerificationHead(s.Last) {
		return false
	}
	return s.Last.ChainSequence < s.Head.ChainSequence && s.Last.SignatureVersion <= s.Head.SignatureVersion
}

func validAuditVerificationCursorBinding(s auditVerificationCursor, scope domain.AuditVerificationScope, now time.Time) bool {
	return s.Version == 1 && s.Scope == scope && scope.Valid() && s.Expires > now.Unix() &&
		s.Limit >= 1 && s.Limit <= domain.AuditVerificationMaxLimit &&
		domain.AuditVerificationText(s.Source, 128) && validAuditVerificationPartition(scope.Tenant, s.Partition)
}

func validAuditVerificationPartition(tenant, partition string) bool {
	prefix := tenant + ":"
	return strings.HasPrefix(partition, prefix) && domain.AuditVerificationText(strings.TrimPrefix(partition, prefix), 256)
}

func validAuditVerificationHead(head domain.AuditVerificationHead) bool {
	id, err := idgen.Parse(head.ID)
	if err != nil || id.String() != head.ID || head.ChainSequence < 1 {
		return false
	}
	hash, err := hex.DecodeString(head.RecordHash)
	return err == nil && len(hash) == sha256.Size && hex.EncodeToString(hash) == head.RecordHash &&
		(head.SignatureVersion == 0 || head.SignatureVersion == 1)
}
