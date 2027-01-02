package discord

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"

	"github.com/bwmarrin/discordgo"
)

const (
	proofReminderInterval = 24 * time.Hour
	closeTimeout          = 10 * time.Second
)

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
	bot      *Bot
	store    proofReminderStore
	problems *problemLog
}

// Remind posts one message with all waiting proofs, at most once a day, if one
// of them waits longer than a day. Before that it closes those whose post was
// deleted, because nobody can review them any more.
func (r *proofReminder) Remind(ctx context.Context, guildID string) {
	var guild *database.Guild
	var pending []waitingProof
	r.problems.withProblems(ctx, guildID, func(ctx context.Context, reported map[string]time.Time) {
		guild, pending = r.due(ctx, guildID, reported)
	})
	if len(pending) == 0 {
		return
	}
	deleted := r.deletedPosts(ctx, guild, pending)
	if errors.Is(ctx.Err(), context.Canceled) || !r.closeDeleted(ctx, guildID, deleted) {
		return // the next round does it
	}
	r.problems.withProblems(ctx, guildID, func(ctx context.Context, reported map[string]time.Time) {
		guild, pending := r.due(ctx, guildID, reported)
		if len(pending) > 0 && r.problems.post(ctx, guildID, proofReminderText(guild, pending), colorToDo) {
			r.problems.save(ctx, guildID, reminderProofQueue)
		}
	})
}

// due returns the proofs to remind the admins of now, or none.
func (r *proofReminder) due(ctx context.Context, guildID string, reported map[string]time.Time) (*database.Guild, []waitingProof) {
	now := clock.Now()
	if last, ok := reported[reminderProofQueue]; ok && now.Sub(last) < proofReminderInterval {
		return nil, nil
	}
	pending, err := r.waiting(ctx, guildID)
	if err != nil {
		log.Printf("[Guild %s] Failed to load the waiting proofs: %v", guildID, err)
		return nil, nil
	}
	if len(pending) == 0 || now.Sub(pending[0].sentAt) <= proofReminderInterval {
		return nil, nil
	}
	guild, err := r.problems.store.Guild(ctx, guildID)
	if err != nil {
		log.Printf("[Guild %s] Failed to load guild for the proof reminder: %v", guildID, err)
		return nil, nil
	}
	if guild.LogChannelID == "" {
		return nil, nil
	}
	return guild, pending
}

// deletedPosts returns the IDs of the posts that Discord says do not exist. It
// looks until ctx is done.
func (r *proofReminder) deletedPosts(ctx context.Context, guild *database.Guild, pending []waitingProof) []string {
	if guild.PBProofsChannelID == "" {
		return nil
	}
	var deleted []string
	for _, proof := range pending {
		if ctx.Err() != nil {
			break
		}
		err := patiently(ctx, func() error { return r.bot.api.lookForMessage(ctx, guild.PBProofsChannelID, proof.messageID) })
		switch {
		case hasCode(err, discordgo.ErrCodeUnknownMessage):
			deleted = append(deleted, proof.messageID)
		case err != nil:
			log.Printf("[Guild %s] Failed to look for the post %s of a waiting proof: %v", guild.GuildID, proof.messageID, err)
		}
	}
	return deleted
}

// closeDeleted rejects the proofs whose posts were deleted. The admins hear it
// first: if that message does not arrive, it closes nothing and reports false, so
// that a later round tries again.
func (r *proofReminder) closeDeleted(ctx context.Context, guildID string, messageIDs []string) bool {
	tell, cancel := context.WithTimeout(context.WithoutCancel(ctx), problemLogTimeout)
	defer cancel()
	var proofs []proof
	for _, messageID := range messageIDs {
		unlock, err := r.lockReview(tell, messageID)
		if err != nil {
			continue // an admin is reviewing it
		}
		defer unlock()
		proof, err := r.bot.findProof(tell, guildID, messageID)
		if err != nil {
			log.Printf("[Guild %s] Failed to load the proof of the deleted post %s: %v", guildID, messageID, err)
			continue
		}
		if proof.status() == database.PBSubmissionPending {
			proofs = append(proofs, proof)
		}
	}
	if len(proofs) == 0 {
		return true
	}
	if !r.problems.post(tell, guildID, closedText(proofs), colorProblem) {
		return false
	}

	// All at the same time, so that a slow proof storage cannot use up the time of
	// the others.
	closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
	defer cancel()
	var wg sync.WaitGroup
	for _, proof := range proofs {
		wg.Go(func() {
			if err := proof.reject(closing, database.SystemReviewerID); err != nil {
				log.Printf("[Guild %s] Failed to close %s, whose post was deleted: %v", guildID, proof.labels().title(proof.labels().kind), err)
			}
		})
	}
	wg.Wait()
	return true
}

func (r *proofReminder) lockReview(ctx context.Context, messageID string) (unlock func(), err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return r.bot.reviewLocks.lock(ctx, messageID)
}

func closedText(proofs []proof) string {
	if len(proofs) == 1 {
		labels := proofs[0].labels()
		return fmt.Sprintf("🗑️ %s\n%s\nIts post was deleted", labels.title(labels.kind+" closed"), labels.names)
	}
	const maxLength = 3900 // leaves room for the last line in an embed
	var text strings.Builder
	fmt.Fprintf(&text, "🗑️ **%d proofs closed, because their posts were deleted**\n", len(proofs))
	for i, proof := range proofs {
		line := "- " + joinParts(proof.labels().short(), proof.labels().names) + "\n"
		if text.Len()+len(line) > maxLength {
			fmt.Fprintf(&text, "and %d more", len(proofs)-i)
			break
		}
		text.WriteString(line)
	}
	return text.String()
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
