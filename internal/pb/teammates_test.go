package pb

import (
	"testing"

	"osrs-events/internal/database"
)

func TestFormatLeaderboardDisplayName(t *testing.T) {
	if got := formatLeaderboardDisplayName("Alice", nil); got != "Alice" {
		t.Fatalf("solo submitter: got %q", got)
	}
	if got := formatLeaderboardDisplayName("Alice", []database.ProofMember{{DisplayName: "Bob"}, {DisplayName: "Charlie"}}); got != "Alice, Bob, Charlie" {
		t.Fatalf("with teammates: got %q", got)
	}
}

func TestSubmissionLeaderboardDisplayName_Fallback(t *testing.T) {
	sub := &database.PBSubmission{DisplayName: "Alice"}
	if got := SubmissionLeaderboardDisplayName(sub); got != "Alice" {
		t.Fatalf("fallback: got %q", got)
	}
	sub.LeaderboardDisplayName = "Alice, Bob"
	if got := SubmissionLeaderboardDisplayName(sub); got != "Alice, Bob" {
		t.Fatalf("leaderboard name: got %q", got)
	}
}
