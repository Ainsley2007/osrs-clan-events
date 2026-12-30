package discord

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
)

const proofReminderInterval = 24 * time.Hour

type proofReminderStore interface {
	PBCategoryBySlug(ctx context.Context, slug string) (*database.PBCategory, error)
	PendingPBSubmissions(ctx context.Context, guildID string) ([]*database.PBSubmission, error)
	PendingSplits(ctx context.Context, guildID string) ([]*database.Split, error)
}

// waitingProof is a PB or a drop split that no admin has reviewed.
type waitingProof struct {
	title, messageID string
	sentAt           time.Time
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
		pending, err := r.waiting(ctx, guildID)
		if err != nil {
			log.Printf("[Guild %s] Failed to load the waiting proofs: %v", guildID, err)
			return
		}
		if len(pending) == 0 || now.Sub(pending[0].sentAt) <= proofReminderInterval {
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

// waiting returns the proofs that wait, oldest first.
func (r *proofReminder) waiting(ctx context.Context, guildID string) ([]waitingProof, error) {
	submissions, err := r.store.PendingPBSubmissions(ctx, guildID)
	if err != nil {
		return nil, err
	}
	splits, err := r.store.PendingSplits(ctx, guildID)
	if err != nil {
		return nil, err
	}
	var waiting []waitingProof
	for _, submission := range submissions {
		category, err := r.store.PBCategoryBySlug(ctx, submission.CategorySlug)
		if err != nil {
			return nil, fmt.Errorf("load the category %s: %w", submission.CategorySlug, err)
		}
		waiting = append(waiting, waitingProof{category.DisplayName, *submission.ProofMessageID, submission.CreatedAt})
	}
	for _, split := range splits {
		waiting = append(waiting, waitingProof{splitTitle(split), split.ProofMessageID, split.CreatedAt})
	}
	slices.SortStableFunc(waiting, func(a, b waitingProof) int { return a.sentAt.Compare(b.sentAt) })
	return waiting, nil
}

func proofReminderText(guild *database.Guild, pending []waitingProof) string {
	const maxLinks = 20
	var text strings.Builder
	if len(pending) == 1 {
		text.WriteString("📋 **1 proof waits for an admin**\n")
	} else {
		fmt.Fprintf(&text, "📋 **%d proofs wait for an admin**\n", len(pending))
	}
	for _, proof := range pending[:min(len(pending), maxLinks)] {
		fmt.Fprintf(&text, "- [%s](%s)\n", truncateRunes(proof.title, 70),
			discordMessageJumpURL(guild.GuildID, guild.PBProofsChannelID, proof.messageID))
	}
	if more := len(pending) - maxLinks; more > 0 {
		fmt.Fprintf(&text, "and %d more in <#%s>", more, guild.PBProofsChannelID)
	}
	return text.String()
}
