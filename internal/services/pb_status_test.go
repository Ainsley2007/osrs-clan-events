package services

import (
	"testing"

	"osrs-events/internal/database"
)

func TestIsPBSubmissionAlreadyReviewed(t *testing.T) {
	if !IsPBSubmissionAlreadyReviewed(database.ErrPBSubmissionNotPending) {
		t.Fatal("expected ErrPBSubmissionNotPending to match already reviewed helper")
	}
}
