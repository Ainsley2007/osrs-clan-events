package discord

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
)

const proofReminderInterval = 24 * time.Hour

type proofReminderStore interface {
	PendingPBSubmissions(ctx context.Context, guildID string) ([]*database.PBSubmission, error)
}

// proofReminder reminds the admins of proofs that wait too long for review.
type proofReminder struct {
	store    proofReminderStore
	problems *problemLog
}

// Remind posts one message with all waiting proofs, at most once a day, if one
// of them waits longer than a day.
func (r *proofReminder) Remind(ctx context.Context, guildID string) {
	r.problems.withProblems(ctx, guildID, func(ctx context.Context, reported map[string]time.Time) {
		now := clock.Now()
		if last, ok := reported[reminderProofQueue]; ok && now.Sub(last) < proofReminderInterval {
			return
		}
		pending, err := r.store.PendingPBSubmissions(ctx, guildID)
		if err != nil {
			log.Printf("[Guild %s] Failed to load the waiting proofs: %v", guildID, err)
			return
		}
		if len(pending) == 0 || now.Sub(pending[0].CreatedAt) <= proofReminderInterval {
			return
		}
		guild, err := r.problems.store.Guild(ctx, guildID)
		if err != nil {
			log.Printf("[Guild %s] Failed to load guild for the proof reminder: %v", guildID, err)
			return
		}
		if r.problems.post(ctx, guildID, proofReminderText(guild, pending), colorToDo) {
			r.problems.save(ctx, guildID, reminderProofQueue)
		}
	})
}

func proofReminderText(guild *database.Guild, pending []*database.PBSubmission) string {
	const maxLinks = 20
	var text strings.Builder
	if len(pending) == 1 {
		text.WriteString("📋 **1 proof waits for review**\n")
	} else {
		fmt.Fprintf(&text, "📋 **%d proofs wait for review**\n", len(pending))
	}
	for _, submission := range pending[:min(len(pending), maxLinks)] {
		fmt.Fprintf(&text, "- [%s](%s)\n", truncateRunes(submission.CategorySlug, 60),
			discordMessageJumpURL(guild.GuildID, guild.PBProofsChannelID, *submission.ProofMessageID))
	}
	if more := len(pending) - maxLinks; more > 0 {
		fmt.Fprintf(&text, "and %d more in <#%s>", more, guild.PBProofsChannelID)
	}
	return text.String()
}
