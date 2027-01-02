// Package proofstorage keeps copies of the proof images of PBs and drop splits,
// so they outlive the Discord attachment URLs they were submitted with.
package proofstorage

import (
	"context"
	"errors"

	"osrs-events/internal/usererr"
)

// ErrUnavailableProof is returned when a proof image could not be downloaded
// or stored.
var ErrUnavailableProof = errors.New("proof media could not be persisted")

// ErrTooBig is returned, with ErrUnavailableProof, for an image over maxProofBytes.
const ErrTooBig = usererr.Error("the picture is too big, at most 10 MB")

// Store keeps durable copies of proof images. The name of a proof must be unique:
// a PB and a drop split can have the same submission number.
type Store interface {
	// PersistFromURL downloads sourceURL and stores it under name,
	// returning the durable public URL of the copy.
	PersistFromURL(ctx context.Context, name, sourceURL string) (proofURL string, err error)
	// Delete removes every stored object for name.
	Delete(ctx context.Context, name string) error
	// Owns reports whether proofURL already points at a copy in this store.
	Owns(proofURL string) bool
}

// OriginalLinks is a Store that copies nothing: a proof keeps the link it was
// submitted with. The dev bot uses it, so it can never touch the clan's proofs.
type OriginalLinks struct{}

// PersistFromURL returns sourceURL.
func (OriginalLinks) PersistFromURL(_ context.Context, _, sourceURL string) (string, error) {
	return sourceURL, nil
}

// Delete does nothing.
func (OriginalLinks) Delete(context.Context, string) error { return nil }

// Owns reports true: no link needs to be copied.
func (OriginalLinks) Owns(string) bool { return true }

func buildPublicURL(baseURL, key string) string {
	if baseURL == "" {
		return key
	}
	for len(baseURL) > 0 && baseURL[len(baseURL)-1] == '/' {
		baseURL = baseURL[:len(baseURL)-1]
	}
	return baseURL + "/" + key
}
