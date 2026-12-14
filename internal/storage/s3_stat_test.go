package storage

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestS3StatDistinguishesMissingFromForbidden(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead || !strings.HasPrefix(r.URL.Path, "/fixture/") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/missing-object") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(server.Close)
	store, err := NewS3(t.Context(), S3Config{Region: "us-east-1", Bucket: "fixture", Endpoint: server.URL,
		AccessKey: "fixture-access", SecretKey: "fixture-secret", UsePathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	if metadata, err := store.Stat(t.Context(), "missing-object"); metadata != nil || !errors.Is(err, ErrNotFound) {
		t.Fatalf("HEAD 404 = %+v, %v, want storage.ErrNotFound", metadata, err)
	}
	if metadata, err := store.Stat(t.Context(), "denied-object"); metadata != nil || err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("HEAD 403 = %+v, %v, want storage error", metadata, err)
	}
}
