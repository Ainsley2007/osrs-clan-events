package competition

import (
	"errors"

	"osrs-events/internal/osrs"
)

// FetchDecision tells whether a guild's week may change on fetched hiscores.
type FetchDecision int

// Fetch decisions.
const (
	FetchUsable      FetchDecision = iota
	FetchFailed                    // an account failed for another reason than "not found"
	FetchTooFewFound               // so few accounts were found that the hiscores are probably broken
)

// minSuccessFraction is the minimum share of accounts that must fetch successfully
// before rollover proceeds when some accounts returned 404. Below this threshold,
// a handful of successes amid mass 404s is treated as a flaky API, not real renames.
const minSuccessFraction = 0.5

// ClassifyFailuresByGuild assigns a decision to each guild based on its snapshot failures.
// Guilds with transient errors (429/5xx/other non-404) are deferred for the entire tick.
// Guilds where too few accounts fetched successfully (including all-404) are deferred.
// Guilds with no failures, or 404s among a majority of successes, proceed to rollover.
func ClassifyFailuresByGuild(result *UpdateSnapshotsForEventsResult) map[string]FetchDecision {
	decisions := make(map[string]FetchDecision)
	if result == nil || len(result.FailedUpdates) == 0 {
		return decisions
	}

	successCount := countUniqueAccountsByGuild(result.SuccessfulPairs)
	notFoundCount := make(map[string]int)
	seenNotFound := make(map[string]map[int64]struct{})

	for _, failed := range result.FailedUpdates {
		if decisions[failed.GuildID] == FetchFailed {
			continue
		}
		var notFoundErr *osrs.PlayerNotFoundError
		if !errors.As(failed.Error, &notFoundErr) {
			decisions[failed.GuildID] = FetchFailed
			continue
		}
		if failed.AccountID == 0 {
			continue
		}
		if seenNotFound[failed.GuildID] == nil {
			seenNotFound[failed.GuildID] = make(map[int64]struct{})
		}
		if _, ok := seenNotFound[failed.GuildID][failed.AccountID]; ok {
			continue
		}
		seenNotFound[failed.GuildID][failed.AccountID] = struct{}{}
		notFoundCount[failed.GuildID]++
	}

	for guildID, nf := range notFoundCount {
		if decisions[guildID] == FetchFailed {
			continue
		}
		sc := successCount[guildID]
		total := sc + nf
		if total == 0 || float64(sc)/float64(total) <= minSuccessFraction {
			decisions[guildID] = FetchTooFewFound
		}
	}

	return decisions
}

func countUniqueAccountsByGuild(pairs []SuccessfulAccountUpdate) map[string]int {
	counts := make(map[string]int)
	seen := make(map[string]map[int64]struct{})
	for _, p := range pairs {
		if p.AccountID == 0 {
			continue
		}
		if seen[p.GuildID] == nil {
			seen[p.GuildID] = make(map[int64]struct{})
		}
		if _, ok := seen[p.GuildID][p.AccountID]; ok {
			continue
		}
		seen[p.GuildID][p.AccountID] = struct{}{}
		counts[p.GuildID]++
	}
	return counts
}
