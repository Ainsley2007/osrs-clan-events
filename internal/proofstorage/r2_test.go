package proofstorage

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPersistFromURL_SetsContentLength(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(minPNG)
	}))
	t.Cleanup(server.Close)

	store := &R2Store{
		httpClient: server.Client(),
	}

	data, contentType, err := store.download(t.Context(), server.URL)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if len(data) != len(minPNG) {
		t.Fatalf("download len = %d, want %d", len(data), len(minPNG))
	}
	if contentType != "image/png" {
		t.Fatalf("content type = %q, want image/png", contentType)
	}
}

func TestPersistFromURLTellsThatAPictureIsTooBig(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, maxProofBytes+1))
	}))
	defer server.Close()
	store, _, _ := newFakeR2(t)
	_, err := store.PersistFromURL(t.Context(), "1", server.URL)
	if !errors.Is(err, ErrTooBig) || !errors.Is(err, ErrUnavailableProof) {
		t.Errorf("PersistFromURL(10 MiB + 1 byte) error = %v, want ErrTooBig and ErrUnavailableProof", err)
	}
}
