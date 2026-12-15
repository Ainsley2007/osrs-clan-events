package pb

import (
	"testing"

	"osrs-events/internal/database"
)

func TestIsPBSubmissionAlreadyReviewed(t *testing.T) {
	if !IsAlreadyReviewed(database.ErrPBSubmissionNotPending) {
		t.Error("IsAlreadyReviewed(ErrPBSubmissionNotPending) = false, want true")
	}
}
