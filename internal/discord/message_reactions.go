package discord

import (
	"log"

	"osrs-events/internal/clock"
	"osrs-events/internal/pb"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) messageReactionAdd(s *discordgo.Session, event *discordgo.MessageReactionAdd) {
	if event == nil || event.GuildID == "" {
		return
	}
	if s.State != nil && s.State.User != nil && event.UserID == s.State.User.ID {
		return
	}

	emoji := event.Emoji.Name
	if emoji != pb.ApproveEmoji && emoji != pb.RejectEmoji {
		return
	}
	if !hasAdminPermission(s, event.GuildID, event.UserID) {
		return
	}

	guildID := event.GuildID
	channelID := event.ChannelID
	messageID := event.MessageID
	userID := event.UserID

	if emoji == pb.RejectEmoji {
		b.wg.Go(func() { b.runPBRejectionFollowUp(s, guildID, channelID, messageID, userID) })
		return
	}

	b.wg.Go(func() { b.runPBApprovalFollowUp(guildID, channelID, messageID, userID) })
}

func (b *Bot) runPBApprovalFollowUp(guildID, channelID, messageID, userID string) {
	ctx, cancel := cmdContext()
	defer cancel()

	if _, ok := b.pbService.PendingProofSubmissionForReaction(ctx, guildID, channelID, messageID); !ok {
		return
	}

	result, err := b.pbService.HandleApproval(ctx, guildID, messageID, userID)
	if err != nil {
		if pb.IsAlreadyReviewed(err) {
			return
		}
		log.Printf("pb approval by %s failed for message %s in guild %s: %v", userID, messageID, guildID, err)
		// Take the ✅ back off so the queue shows the submission is still
		// pending (e.g. self-approval, or a time that no longer improves).
		if rmErr := b.session.MessageReactionRemove(channelID, messageID, pb.ApproveEmoji, userID); rmErr != nil {
			log.Printf("failed to remove approve reaction after failed pb approval on message %s: %v", messageID, rmErr)
		}
		return
	}

	if sub := result.Submission; sub != nil {
		log.Printf("[Guild %s] PB submission %d approved by %s: %s %s by %s", guildID, sub.ID, userID, sub.CategorySlug, derefString(sub.TimeText), sub.DisplayName)
	}
	b.pbBoard.RunApprovalFollowUp(channelID, result, userID, clock.Now())
}

// derefString returns *p, or "" when p is nil.
func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func (b *Bot) runPBRejectionFollowUp(s *discordgo.Session, guildID, channelID, messageID, userID string) {
	ctx, cancel := cmdContext()
	defer cancel()

	if _, ok := b.pbService.PendingProofSubmissionForReaction(ctx, guildID, channelID, messageID); !ok {
		return
	}

	submission, err := b.pbService.HandleRejection(ctx, guildID, messageID, userID)
	if err != nil {
		if pb.IsAlreadyReviewed(err) {
			return
		}
		log.Printf("pb rejection by %s failed for message %s in guild %s: %v", userID, messageID, guildID, err)
		return
	}
	log.Printf("[Guild %s] PB submission %d rejected by %s: %s %s by %s", guildID, submission.ID, userID, submission.CategorySlug, derefString(submission.TimeText), submission.DisplayName)

	if submission.ProofMessageID != nil {
		if err := s.ChannelMessageDelete(channelID, *submission.ProofMessageID); err != nil {
			log.Printf("failed to delete rejected pb proof message %s: %v", *submission.ProofMessageID, err)
		}
	}
}
