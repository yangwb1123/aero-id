package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/storage"
)

func TestValidateFramedAuditExportMetadataUsesOriginalUnknownArtifactCheckpoint(t *testing.T) {
	fixture := newFramedAuditVerificationFixture(t)
	if err := fixture.service.validateFramedAuditExportMetadata(fixture.job, fixture.key, fixture.metadata); err != nil {
		t.Fatalf("validate checkpoint = %v", err)
	}
	if fixture.job.Status != domain.SyncJobUnknown || fixture.job.Result["_storage_key"] != fixture.key {
		t.Fatalf("validation changed the job: %+v", fixture.job)
	}
	if size, err := fixture.service.verifyFramedAuditExport(t.Context(), bytes.NewReader(fixture.wire), fixture.metadata); err != nil || size != int64(len(fixture.plain)) {
		t.Fatalf("verify original checkpoint = %d/%v", size, err)
	}
}

func TestValidateFramedAuditExportMetadataRejectsMalformedOrMismatchedCheckpoint(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		change     func(*framedAuditVerificationFixture)
	}{
		{"wrong job kind", "export.invalid_artifact", func(f *framedAuditVerificationFixture) { f.job.JobType = domain.SyncJobExport }},
		{"missing job account", "export.invalid_artifact", func(f *framedAuditVerificationFixture) { f.job.AccountID = domain.ID{} }},
		{"wrong job pointer", "export.invalid_artifact", func(f *framedAuditVerificationFixture) { f.job.Result["_storage_key"] = "new-key" }},
		{"missing metadata", "export.metadata_unavailable", func(f *framedAuditVerificationFixture) { f.metadata = nil }},
		{"wrong metadata job", "export.integrity_failed", func(f *framedAuditVerificationFixture) { f.metadata.JobID = idgen.NewID() }},
		{"wrong metadata kind", "export.integrity_failed", func(f *framedAuditVerificationFixture) { f.metadata.Kind = "export" }},
		{"wrong metadata key", "export.integrity_failed", func(f *framedAuditVerificationFixture) { f.metadata.StorageKey = "other-key" }},
		{"absent codec marker", "export.invalid_artifact", func(f *framedAuditVerificationFixture) { delete(f.metadata.Continuation, artifactCodecKey) }},
		{"wrong codec marker", "export.invalid_artifact", func(f *framedAuditVerificationFixture) { f.metadata.Continuation[artifactCodecKey] = "future" }},
		{"malformed codec marker", "export.invalid_artifact", func(f *framedAuditVerificationFixture) {
			f.metadata.Continuation[artifactCodecKey] = []string{auditExportFramesV2Codec}
		}},
		{"malformed original result", "export.invalid_artifact", func(f *framedAuditVerificationFixture) { f.metadata.Continuation["_artifact_result"] = nil }},
		{"wrong original key", "export.invalid_artifact", func(f *framedAuditVerificationFixture) { f.original["_storage_key"] = "other-key" }},
		{"wrong original tenant", "export.invalid_artifact", func(f *framedAuditVerificationFixture) { f.original["tenant_id"] = "different-tenant" }},
		{"wrong original account", "export.invalid_artifact", func(f *framedAuditVerificationFixture) { f.original["account_id"] = idgen.NewID().String() }},
		{"extended expiry", "export.invalid_artifact", func(f *framedAuditVerificationFixture) { f.job.Result["expires_at"] = f.expires.Add(time.Microsecond) }},
		{"expired", "export.invalid_artifact", func(f *framedAuditVerificationFixture) {
			past := time.Now().UTC().Add(-time.Second)
			f.original["expires_at"], f.job.Result["expires_at"] = past, past
		}},
		{"missing original digest", "export.integrity_failed", func(f *framedAuditVerificationFixture) { delete(f.original, "manifest_digest") }},
		{"different public digest", "export.integrity_failed", func(f *framedAuditVerificationFixture) { f.job.Result["manifest_digest"] = strings.Repeat("a", 64) }},
		{"noncanonical matching digests", "export.integrity_failed", func(f *framedAuditVerificationFixture) {
			upper := strings.Repeat("A", 64)
			f.original["manifest_digest"], f.job.Result["manifest_digest"] = upper, upper
		}},
		{"malformed whole SHA", "export.integrity_failed", func(f *framedAuditVerificationFixture) { f.metadata.ManifestSHA256 = strings.Repeat("x", 64) }},
		{"noncanonical whole SHA", "export.integrity_failed", func(f *framedAuditVerificationFixture) { f.metadata.ManifestSHA256 = strings.Repeat("A", 64) }},
		{"impossibly small encoding", "export.integrity_failed", func(f *framedAuditVerificationFixture) { f.metadata.SizeBytes = 75 }},
		{"encoded size over service limit", "export.integrity_failed", func(f *framedAuditVerificationFixture) { f.service.maxExport = 10 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newFramedAuditVerificationFixture(t)
			tc.change(fixture)
			err := fixture.service.validateFramedAuditExportMetadata(fixture.job, fixture.key, fixture.metadata)
			if requireAppError(t, err).Code != tc.code {
				t.Fatalf("validate checkpoint = %v, want %s", err, tc.code)
			}
		})
	}
}

func TestVerifyFramedAuditExportRequiresExactDigestSizeAndTerminal(t *testing.T) {
	for _, scenario := range []string{"wrong whole SHA", "wrong encoded size", "terminal tampered", "same-size reordered JSON", "wrong export key"} {
		t.Run(scenario, func(t *testing.T) {
			fixture := newFramedAuditVerificationFixture(t)
			metadata := fixture.metadata
			switch scenario {
			case "wrong whole SHA":
				metadata.ManifestSHA256 = strings.Repeat("a", 64)
			case "wrong encoded size":
				metadata.SizeBytes++
			case "terminal tampered":
				fixture.wire[len(fixture.wire)-1] ^= 1
			case "same-size reordered JSON":
				fields := bytes.SplitN(fixture.plain[1:], []byte(","), 3)
				different := bytes.Join([][]byte{append([]byte{'{'}, fields[1]...), fields[0], fields[2]}, []byte(","))
				if len(different) != len(fixture.plain) || !json.Valid(different) || bytes.Equal(different, fixture.plain) {
					t.Fatal("digest test requires different valid JSON of the same size")
				}
				fixture.wire = encodeFramedAuditFixture(t, fixture.service.exportKey, different)
			case "wrong export key":
				fixture.service.exportKey = deriveExportKey("incorrect export key")
			}
			size, err := fixture.service.verifyFramedAuditExport(t.Context(), bytes.NewReader(fixture.wire), metadata)
			if size != 0 || requireAppError(t, err).Code != "export.integrity_failed" {
				t.Fatalf("verify = %d/%v, want integrity failure", size, err)
			}
		})
	}
}

func TestVerifyFramedAuditExportBoundsRemoteReadsAndPropagatesReaderFailure(t *testing.T) {
	fixture := newFramedAuditVerificationFixture(t)
	metadata := fixture.metadata
	for _, wire := range [][]byte{
		append(bytes.Clone(fixture.wire), bytes.Repeat([]byte{1}, 100_000)...),
		encodeFramedAuditFixture(t, fixture.service.exportKey, bytes.Repeat([]byte{1}, 100_000)),
	} {
		reader := bytes.NewReader(wire)
		size, err := fixture.service.verifyFramedAuditExport(t.Context(), reader, metadata)
		if size != 0 || requireAppError(t, err).Code != "export.integrity_failed" || reader.Size()-int64(reader.Len()) != metadata.SizeBytes+1 {
			t.Fatalf("verify read %d bytes, size %d, error %v", reader.Size()-int64(reader.Len()), size, err)
		}
	}
	readErr := errors.New("synthetic object read error")
	source := exportFrameReaderFunc(func([]byte) (int, error) { return 0, readErr })
	if size, err := fixture.service.verifyFramedAuditExport(t.Context(), source, metadata); size != 0 || requireAppError(t, err).Code != "export.read_failed" || !errors.Is(err, readErr) {
		t.Fatalf("verify reader failure = %d/%v", size, err)
	}
	reader := bytes.NewReader(fixture.wire)
	metadata.SizeBytes = math.MaxInt64
	if size, err := fixture.service.verifyFramedAuditExport(t.Context(), reader, metadata); size != 0 || requireAppError(t, err).Code != "export.integrity_failed" || reader.Size() != int64(reader.Len()) {
		t.Fatalf("verify should reject invalid size before any read: %d/%v", size, err)
	}
}

type framedAuditVerificationFixture struct {
	service  *syncJobService
	job      *domain.SyncJob
	metadata *repository.ArtifactMetadata
	key      string
	expires  time.Time
	original map[string]any
	plain    []byte
	wire     []byte
}

func newFramedAuditVerificationFixture(t *testing.T) *framedAuditVerificationFixture {
	t.Helper()
	job := &domain.SyncJob{ID: idgen.NewID(), AccountID: idgen.NewID(), TenantID: "tenant-a", JobType: domain.SyncJobAuditExport,
		Status: domain.SyncJobUnknown, LeaseKind: "reconcile", LeaseOwner: "repair-lease"}
	key, err := storage.JobArtifactKey("original-lease", job.ID, string(job.JobType))
	if err != nil {
		t.Fatal(err)
	}
	generated := time.Now().UTC()
	expires := generated.Add(time.Minute)
	manifest := map[string]any{"job_id": job.ID.String(), "account_id": job.AccountID.String(), "tenant_id": job.TenantID,
		"type": string(job.JobType), "schema_version": 1, "generated_at": generated, "expires_at": expires,
		"event_count": 1, "events": []map[string]any{{"action": "synthetic"}}}
	manifest["manifest_digest"] = auditExportDigest(manifest)
	plain, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	original := artifactResultMetadata(job.JobType, manifest)
	original["_storage_key"] = key
	job.Result = maps.Clone(original)
	exportKey := deriveExportKey("framed verification synthetic key")
	wire := encodeFramedAuditFixture(t, exportKey, plain)
	sum := sha256.Sum256(plain)
	metadata := &repository.ArtifactMetadata{JobID: job.ID, Kind: string(job.JobType), StorageKey: key,
		ManifestSHA256: hex.EncodeToString(sum[:]), SizeBytes: int64(len(wire)),
		Continuation: map[string]any{artifactCodecKey: auditExportFramesV2Codec, "_artifact_result": original}}
	return &framedAuditVerificationFixture{service: &syncJobService{exportKey: exportKey, maxExport: 1 << 20},
		job: job, metadata: metadata, key: key, expires: expires, original: original, plain: plain, wire: wire}
}

func encodeFramedAuditFixture(t *testing.T, key, plain []byte) []byte {
	t.Helper()
	var result bytes.Buffer
	if err := encodeExportFrames(t.Context(), &result, bytes.NewReader(plain), key, int64(len(plain))); err != nil {
		t.Fatal(err)
	}
	return result.Bytes()
}
