package pb

import (
	"strings"

	"osrs-events/internal/database"
)

func formatLeaderboardDisplayName(submitter string, teammates []database.ProofMember) string {
	submitter = strings.TrimSpace(submitter)
	if len(teammates) == 0 {
		return submitter
	}
	parts := make([]string, 0, 1+len(teammates))
	parts = append(parts, submitter)
	for _, teammate := range teammates {
		if trimmed := strings.TrimSpace(teammate.DisplayName); trimmed != "" {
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

// Members returns the submitter and the teammates that the bot knows.
func Members(submission *database.PBSubmission) []database.ProofMember {
	submitter := database.ProofMember{DiscordUserID: submission.DiscordUserID, DisplayName: submission.DisplayName}
	return append([]database.ProofMember{submitter}, submission.Teammates...)
}

// HasUnknownTeammates reports whether the submission names teammates and is from
// before the bot stored who they are.
func HasUnknownTeammates(submission *database.PBSubmission) bool {
	return len(submission.Teammates) == 0 && SubmissionLeaderboardDisplayName(submission) != strings.TrimSpace(submission.DisplayName)
}
