package proofstorage

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// fakeS3 is a minimal path-style S3 API holding objects in memory.
type fakeS3 struct {
	mu          sync.Mutex
	bucket      string
	objects     map[string]string // key -> content type
	failDeletes bool
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, _ = io.Copy(io.Discard, r.Body)

	path := strings.TrimPrefix(r.URL.Path, "/")
	bucket, key, _ := strings.Cut(path, "/")
	if bucket != f.bucket {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `<Error><Code>NoSuchBucket</Code></Error>`)
		return
	}
	switch {
	case r.Method == http.MethodHead && key == "":
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPut:
		f.objects[key] = r.Header.Get("Content-Type")
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodDelete:
		if f.failDeletes {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `<Error><Code>InternalError</Code></Error>`)
			return
		}
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && key == "":
		prefix := r.URL.Query().Get("prefix")
		var keys []string
		for k := range f.objects {
			if strings.HasPrefix(k, prefix) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		var b strings.Builder
		fmt.Fprintf(&b, `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>%s</Name><Prefix>%s</Prefix><KeyCount>%d</KeyCount><IsTruncated>false</IsTruncated>`, f.bucket, prefix, len(keys))
		for _, k := range keys {
			fmt.Fprintf(&b, `<Contents><Key>%s</Key></Contents>`, k)
		}
		b.WriteString(`</ListBucketResult>`)
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprint(w, b.String())
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeS3) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keys []string
	for k := range f.objects {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

var testR2Config = R2Config{
	AccountID: "acct", AccessKeyID: "key", SecretAccessKey: "secret",
	Bucket: "proofs", PublicBaseURL: "https://cdn.example/",
}

// newFakeR2 returns a store backed by a fake S3 API and an image server
// that serves a PNG at /proof.png and 404 elsewhere.
func newFakeR2(t *testing.T) (*R2Store, *fakeS3, string) {
	t.Helper()
	s3 := &fakeS3{bucket: "proofs", objects: make(map[string]string)}
	api := httptest.NewServer(s3)
	t.Cleanup(api.Close)
	images := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/proof.png" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(minPNG)
	}))
	t.Cleanup(images.Close)
	return newR2Store(testR2Config, api.URL), s3, images.URL
}

func TestPersistFromURLUploadsAndDeletes(t *testing.T) {
	ctx := t.Context()
	store, s3, images := newFakeR2(t)

	got, err := store.PersistFromURL(ctx, "42", images+"/proof.png")
	if err != nil {
		t.Fatalf("PersistFromURL: %v", err)
	}
	if want := "https://cdn.example/42.png"; got != want {
		t.Errorf("PersistFromURL() = %q, want %q", got, want)
	}
	if !store.Owns(got) {
		t.Errorf("Owns(%q) = false, want true", got)
	}
	if _, err := store.PersistFromURL(ctx, "4", images+"/proof.png"); err != nil {
		t.Fatalf("PersistFromURL(4): %v", err)
	}
	if _, err := store.PersistFromURL(ctx, "split-4", images+"/proof.png"); err != nil {
		t.Fatalf("PersistFromURL(split-4): %v", err)
	}
	if diff := cmp.Diff([]string{"4.png", "42.png", "split-4.png"}, s3.keys()); diff != "" {
		t.Errorf("stored keys mismatch (-want +got):\n%s", diff)
	}
	if s3.objects["42.png"] != "image/png" {
		t.Errorf("stored content type = %q, want image/png", s3.objects["42.png"])
	}

	// Deleting split 4 must not touch PB 4, and deleting PB 4 not PB 42.
	if err := store.Delete(ctx, "split-4"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if diff := cmp.Diff([]string{"4.png", "42.png"}, s3.keys()); diff != "" {
		t.Errorf("keys after deleting the split mismatch (-want +got):\n%s", diff)
	}
	if err := store.Delete(ctx, "4"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if diff := cmp.Diff([]string{"42.png"}, s3.keys()); diff != "" {
		t.Errorf("keys after delete mismatch (-want +got):\n%s", diff)
	}
}

func TestPersistFromURLDownloadFailure(t *testing.T) {
	store, s3, images := newFakeR2(t)

	_, err := store.PersistFromURL(t.Context(), "1", images+"/expired.png")
	if !errors.Is(err, ErrUnavailableProof) {
		t.Errorf("PersistFromURL(404 image) error = %v, want ErrUnavailableProof", err)
	}
	if keys := s3.keys(); len(keys) != 0 {
		t.Errorf("stored keys = %v, want none", keys)
	}
}

func TestPersistFromURLUploadFailure(t *testing.T) {
	store, _, images := newFakeR2(t)
	store.bucket = "missing"

	if _, err := store.PersistFromURL(t.Context(), "1", images+"/proof.png"); !errors.Is(err, ErrUnavailableProof) {
		t.Errorf("PersistFromURL(bad bucket) error = %v, want ErrUnavailableProof", err)
	}
}

func TestDeleteReportsFailure(t *testing.T) {
	store, s3, images := newFakeR2(t)
	if _, err := store.PersistFromURL(t.Context(), "5", images+"/proof.png"); err != nil {
		t.Fatalf("PersistFromURL: %v", err)
	}
	s3.failDeletes = true

	if err := store.Delete(t.Context(), "5"); err == nil {
		t.Error("Delete() error = nil, want the delete error")
	}
}

func TestHealthCheck(t *testing.T) {
	store, s3, _ := newFakeR2(t)

	got, err := store.HealthCheck(t.Context())
	if err != nil {
		t.Fatalf("HealthCheck: %v", err)
	}
	if want := "https://cdn.example/" + healthCheckKey; got != want {
		t.Errorf("HealthCheck() = %q, want %q", got, want)
	}
	if keys := s3.keys(); len(keys) != 0 {
		t.Errorf("keys after HealthCheck = %v, want the check object deleted", keys)
	}

	store.bucket = "missing"
	if _, err := store.HealthCheck(t.Context()); err == nil {
		t.Error("HealthCheck(missing bucket) error = nil, want an error")
	}
}

func TestDownloadRejectsLargeFiles(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, maxProofBytes+1))
	}))
	t.Cleanup(server.Close)
	store := &R2Store{httpClient: server.Client()}

	if _, _, err := store.download(t.Context(), server.URL); err == nil {
		t.Error("download(10 MiB + 1 byte) error = nil, want too large")
	}
}

func TestR2Config(t *testing.T) {
	if !testR2Config.Enabled() {
		t.Errorf("Enabled() = false for a full config, missing %v", testR2Config.MissingEnvVars())
	}
	partial := R2Config{AccountID: "acct", Bucket: " "}
	want := []string{"R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY", "R2_BUCKET", "R2_PUBLIC_BASE_URL"}
	if diff := cmp.Diff(want, partial.MissingEnvVars()); diff != "" {
		t.Errorf("MissingEnvVars() mismatch (-want +got):\n%s", diff)
	}
	if partial.Enabled() {
		t.Error("Enabled() = true for a partial config, want false")
	}
	if _, err := NewR2Store(partial); err == nil {
		t.Error("NewR2Store(partial) error = nil, want an error")
	}
	if _, err := NewR2Store(testR2Config); err != nil {
		t.Errorf("NewR2Store(full): %v", err)
	}
}

func TestOwns(t *testing.T) {
	store := &R2Store{publicBaseURL: "https://cdn.example/"}
	tests := map[string]bool{
		"https://cdn.example/1.png":        true,
		"https://cdn.example.evil/1.png":   false,
		"https://cdn.discordapp.com/1.png": false,
	}
	for url, want := range tests {
		if got := store.Owns(url); got != want {
			t.Errorf("Owns(%q) = %t, want %t", url, got, want)
		}
	}
	if (&R2Store{}).Owns("https://anything/1.png") {
		t.Error("Owns() with no public base URL = true, want false")
	}
}
