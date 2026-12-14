package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/aero/aero-id/internal/pkg/idgen"
)

const lostAckBucket = "original-export-artifacts"

func TestS3JobArtifactSurvivesLostPutResponse(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	fixture := &lostS3UploadResponse{t: t}
	store := newLostAckS3(t, fixture)
	jobID := idgen.NewID()
	key, err := JobArtifactKey("original-lease", jobID, "export")
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("opaque original export artifact\x00\xff")
	written, size, err := store.PutJobArtifact(ctx, "original-lease", jobID, "export", bytes.NewReader(payload))
	assertLostUploadAck(t, written, size, err)
	fixture.assertCheckpointPreserved(t, "/"+lostAckBucket+"/"+key)
	assertS3ArtifactBytes(t, ctx, store, key, payload)
}

func TestS3OrdinaryPutStillCleansUpOnLostResponse(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	fixture := &lostS3UploadResponse{t: t}
	store := newLostAckS3(t, fixture)
	key, size, err := store.Put(ctx, "file-owner", "upload.bin", bytes.NewReader([]byte("synthetic file data")))
	assertLostUploadAck(t, key, size, err)
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if len(fixture.putPaths) != 1 || len(fixture.deletePaths) != 1 || fixture.putPaths[0] != fixture.deletePaths[0] || fixture.object != nil {
		t.Fatalf("ordinary upload cleanup mismatch: PUT %v, DELETE %v, object present %t", fixture.putPaths, fixture.deletePaths, fixture.object != nil)
	}
}

func TestS3JobArtifactSurvivesLostMultipartCompleteResponse(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	jobID := idgen.NewID()
	key, err := JobArtifactKey("original-lease", jobID, "audit_export")
	if err != nil {
		t.Fatal(err)
	}
	path := "/" + lostAckBucket + "/" + key
	fixture := &lostS3MultipartCompletion{
		lostS3UploadResponse: lostS3UploadResponse{t: t},
		path:                 path,
		parts:                make(map[string][]byte),
	}
	store := newLostAckS3(t, fixture)
	payload := bytes.Repeat([]byte{0x7d}, int(manager.DefaultUploadPartSize)+1)
	payload[len(payload)-1] = 0xfe
	written, size, err := store.PutJobArtifact(ctx, "original-lease", jobID, "audit_export", bytes.NewReader(payload))
	assertLostUploadAck(t, written, size, err)
	fixture.assertCheckpointPreserved(t, path)
	fixture.mu.Lock()
	parts, aborts := len(fixture.parts), fixture.aborts
	fixture.mu.Unlock()
	if parts != 2 || aborts != 1 {
		t.Fatalf("multipart requests: %d parts, %d upload-ID aborts", parts, aborts)
	}
	assertS3ArtifactBytes(t, ctx, store, key, payload)
}

func newLostAckS3(t *testing.T, handler http.Handler) *S3 {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &S3{
		cfg: S3Config{Bucket: lostAckBucket},
		client: s3.New(s3.Options{
			Region:       "us-east-1",
			BaseEndpoint: aws.String(server.URL),
			UsePathStyle: true,
			Credentials:  credentials.NewStaticCredentialsProvider("synthetic", "synthetic", ""),
			HTTPClient:   server.Client(),
			Retryer:      aws.NopRetryer{},
		}),
	}
}

func assertLostUploadAck(t *testing.T, key string, size int64, err error) {
	t.Helper()
	if key != "" || size != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("upload result = %q, %d, %v, want empty key, zero size and lost response", key, size, err)
	}
}

func assertS3ArtifactBytes(t *testing.T, ctx context.Context, store *S3, key string, expected []byte) {
	t.Helper()
	body, err := store.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	got, readErr := io.ReadAll(body)
	if err := errors.Join(readErr, body.Close()); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, expected) {
		t.Fatalf("original artifact bytes differ (%d received, %d expected)", len(got), len(expected))
	}
}

type lostS3UploadResponse struct {
	t                     *testing.T
	mu                    sync.Mutex
	object                []byte
	putPaths, deletePaths []string
}

func (f *lostS3UploadResponse) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPut:
		data, err := io.ReadAll(r.Body)
		if err != nil {
			f.t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.commitWithoutResponse(w, r.URL.Path, data)
	case http.MethodDelete:
		f.mu.Lock()
		f.deletePaths = append(f.deletePaths, r.URL.Path)
		f.object = nil
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case http.MethodGet:
		f.mu.Lock()
		var data []byte
		if len(f.putPaths) == 1 && f.putPaths[0] == r.URL.Path {
			data = f.object
		}
		f.mu.Unlock()
		if data == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(data)
	default:
		f.t.Errorf("unexpected S3 request %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *lostS3UploadResponse) commitWithoutResponse(w http.ResponseWriter, path string, data []byte) {
	f.mu.Lock()
	f.putPaths = append(f.putPaths, path)
	f.object = data
	f.mu.Unlock()
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		f.t.Error("lost response fixture requires a hijackable HTTP connection")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	conn, _, err := hijacker.Hijack()
	if err != nil {
		f.t.Error(err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	_ = conn.Close()
}

func (f *lostS3UploadResponse) assertCheckpointPreserved(t *testing.T, putPath string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.putPaths) != 1 || f.putPaths[0] != putPath {
		t.Fatalf("object writes = %v, want [%s]", f.putPaths, putPath)
	}
	if len(f.deletePaths) != 0 {
		t.Fatalf("object DELETEs = %v, want none", f.deletePaths)
	}
}

type lostS3MultipartCompletion struct {
	lostS3UploadResponse
	path   string
	parts  map[string][]byte
	aborts int
}

func (f *lostS3MultipartCompletion) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const uploadID = "test-upload-id"
	if r.URL.Path != f.path {
		f.t.Errorf("object request to %q, want %q", r.URL.Path, f.path)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	query := r.URL.Query()
	switch {
	case r.Method == http.MethodPost && query.Has("uploads"):
		_, _ = io.WriteString(w, `<InitiateMultipartUploadResult><UploadId>`+uploadID+`</UploadId></InitiateMultipartUploadResult>`)
	case r.Method == http.MethodPut && query.Get("uploadId") == uploadID:
		data, err := io.ReadAll(r.Body)
		if err != nil {
			f.t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.parts[query.Get("partNumber")] = data
		f.mu.Unlock()
		w.Header().Set("ETag", `"part-etag"`)
	case r.Method == http.MethodPost && query.Get("uploadId") == uploadID:
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			f.t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		data := append(bytes.Clone(f.parts["1"]), f.parts["2"]...)
		f.mu.Unlock()
		f.commitWithoutResponse(w, r.URL.Path, data)
	case r.Method == http.MethodDelete && query.Get("uploadId") == uploadID:
		f.mu.Lock()
		f.aborts++
		f.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<Error><Code>NoSuchUpload</Code></Error>`)
	default:
		f.lostS3UploadResponse.ServeHTTP(w, r)
	}
}
