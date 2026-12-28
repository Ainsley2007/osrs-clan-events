// Package proofstorage keeps copies of PB proof images, so they outlive the
// Discord attachment URLs they were submitted with.
package proofstorage

import (
	"context"
	"errors"
	"fmt"
)

// ErrUnavailableProof is returned when a proof image could not be downloaded
// or stored.
var ErrUnavailableProof = errors.New("proof media could not be persisted")

// Store keeps durable copies of PB proof images.
type Store interface {
	// PersistFromURL downloads sourceURL and stores it under submissionID,
	// returning the durable public URL of the copy.
	PersistFromURL(ctx context.Context, submissionID int64, sourceURL string) (proofURL string, err error)
	// DeleteBySubmissionID removes every stored object for submissionID.
	DeleteBySubmissionID(ctx context.Context, submissionID int64) error
	// Owns reports whether proofURL already points at a copy in this store.
	Owns(proofURL string) bool
}

// OriginalLinks is a Store that copies nothing: a proof keeps the link it was
// submitted with. The dev bot uses it, so it can never touch the clan's proofs.
type OriginalLinks struct{}

// PersistFromURL returns sourceURL.
func (OriginalLinks) PersistFromURL(_ context.Context, _ int64, sourceURL string) (string, error) {
	return sourceURL, nil
}

// DeleteBySubmissionID does nothing.
func (OriginalLinks) DeleteBySubmissionID(context.Context, int64) error { return nil }

// Owns reports true: no link needs to be copied.
func (OriginalLinks) Owns(string) bool { return true }

func objectKey(submissionID int64, ext string) string {
	return fmt.Sprintf("%d%s", submissionID, ext)
}

func buildPublicURL(baseURL, key string) string {
	if baseURL == "" {
		return key
	}
	for len(baseURL) > 0 && baseURL[len(baseURL)-1] == '/' {
		baseURL = baseURL[:len(baseURL)-1]
	}
	return baseURL + "/" + key
}
