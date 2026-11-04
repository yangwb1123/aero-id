package domain

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	AuditVerificationDefaultLimit   = 50
	AuditVerificationMaxLimit       = 100
	AuditVerificationMaxCursorBytes = 8192
)

// AuditVerificationRequest accepts selectors on the first page, or an opaque
// continuation. Repeated selectors/limit on continuations must match exactly.
type AuditVerificationRequest struct {
	Source    string
	Partition string
	Limit     int
	Cursor    string
}

// AuditVerificationScope is supplied exclusively by the verified service context.
type AuditVerificationScope struct {
	Tenant string `json:"tenant"`
	Actor  string `json:"actor"`
	Client string `json:"client"`
	Issuer string `json:"issuer"`
}

type AuditVerificationHead struct {
	ID               string `json:"id"`
	ChainSequence    int64  `json:"chain_sequence,string"`
	RecordHash       string `json:"record_hash"`
	SignatureVersion int    `json:"signature_version"`
}

// AuditVerificationPage is evidence about a bounded prefix ending at Head,
// not a cross-request database snapshot or an external/WORM attestation.
type AuditVerificationPage struct {
	Source            string                `json:"source"`
	Partition         string                `json:"partition"`
	Head              AuditVerificationHead `json:"head"`
	Last              AuditVerificationHead `json:"last"`
	PageStartSequence int64                 `json:"page_start_sequence,string"`
	PageCount         int64                 `json:"page_count,string"`
	VerifiedCount     int64                 `json:"verified_count,string"`
	Limit             int                   `json:"limit"`
	NextCursor        string                `json:"next_cursor"`
	Complete          bool                  `json:"complete"`
	Verified          bool                  `json:"verified"`
	Empty             bool                  `json:"empty"`
	Status            string                `json:"status"`
}

func (r AuditVerificationRequest) Valid() bool {
	if r.Limit < 0 || r.Limit > AuditVerificationMaxLimit || len(r.Cursor) > AuditVerificationMaxCursorBytes {
		return false
	}
	if r.Cursor == "" {
		return AuditVerificationText(r.Source, 128) && AuditVerificationText(r.Partition, 256)
	}
	if r.Source == "" && r.Partition == "" {
		return true
	}
	return AuditVerificationText(r.Source, 128) && AuditVerificationText(r.Partition, 256)
}

func (s AuditVerificationScope) Valid() bool {
	return AuditVerificationText(s.Tenant, 128) && AuditVerificationText(s.Actor, 256) &&
		AuditVerificationText(s.Client, 256) && AuditVerificationText(s.Issuer, 512)
}

// Reject ambiguous boundary whitespace instead of silently trimming opaque IDs.
func AuditVerificationText(value string, maxBytes int) bool {
	if value == "" || len(value) > maxBytes || !utf8.ValidString(value) || strings.TrimSpace(value) != value {
		return false
	}
	return strings.IndexFunc(value, unicode.IsControl) < 0
}
