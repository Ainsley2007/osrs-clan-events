package services

import (
	"strings"

	"osrs-events/internal/database"
)

func formatLeaderboardDisplayName(submitter string, teammates []string) string {
	submitter = strings.TrimSpace(submitter)
	if len(teammates) == 0 {
		return submitter
	}
	parts := make([]string, 0, 1+len(teammates))
	parts = append(parts, submitter)
	for _, name := range teammates {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return strings.Join(parts, ", ")
}

// SubmissionLeaderboardDisplayName is the name a submission is listed under
// on the leaderboard: the submitter and any teammates.
func SubmissionLeaderboardDisplayName(submission *database.PBSubmission) string {
	if submission == nil {
		return ""
	}
	if strings.TrimSpace(submission.LeaderboardDisplayName) != "" {
		return submission.LeaderboardDisplayName
	}
	return submission.DisplayName
}
