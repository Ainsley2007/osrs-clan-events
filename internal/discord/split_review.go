package discord

import (
	"context"
	"fmt"
	"time"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/pb"
	"osrs-events/internal/splits"

	"github.com/bwmarrin/discordgo"
)

// PostSplitForReview posts a split to the proof queue channel with the approve
// and reject reactions.
func (b *pbBoard) PostSplitForReview(channelID string, split *database.Split) (string, error) {
	return b.postForReview(channelID, &discordgo.MessageEmbed{
		Title: "Drop Split Review",
		Description: fmt.Sprintf(
			"**%s**\n**Player:** %s\n**Total value:** %s\n**Points:** %s\n\nReact with %s to accept or %s to reject.",
			splitTitle(split), escapeMarkdown(split.Member.DisplayName), splitValue(split), pointsWon(competition.SplitPoints(split.Value)), pb.ApproveEmoji, pb.RejectEmoji),
		Color:     0xF97316,
		Timestamp: split.CreatedAt.Format(time.RFC3339),
		Image:     &discordgo.MessageEmbedImage{URL: split.ProofURL},
	})
}

// splitProof is a drop split in the proof queue.
type splitProof struct {
	bot   *Bot
	split *database.Split
}

func (p *splitProof) status() database.PBSubmissionStatus { return p.split.Status }

func (p *splitProof) describe() string {
	return fmt.Sprintf("the **%s** · %s of %s", splitTitle(p.split), splits.FormatValue(p.split.Value), memberLabel(p.split.Member.DiscordUserID))
}

func (p *splitProof) approve(ctx context.Context, adminID string) (*approval, error) {
	award, err := p.bot.splitService.Approve(ctx, p.split, adminID)
	if err != nil {
		return nil, err
	}
	points := p.bot.whyBeforeStart()
	if len(award.Members) > 0 {
		points = adminPoints(award.Members)
	}
	return &approval{line: p.line(award.Members), points: points, award: award}, nil
}

func (p *splitProof) reject(ctx context.Context, adminID string) error {
	return p.bot.splitService.Reject(ctx, p.split, adminID)
}

func (p *splitProof) reviewer() string { return p.split.ReviewedBy }

func (p *splitProof) approvedEarlier(ctx context.Context) (*approval, error) {
	paid, err := p.bot.splitService.Paid(ctx, p.split)
	if err != nil {
		return nil, err
	}
	return &approval{line: p.line(paid), points: earlierPoints(paid)}, nil
}

func (p *splitProof) line(paid []database.MemberAward) string {
	return approvedProofLine(splitTitle(p.split), p.split.ProofURL, escapeMarkdown(p.split.Member.DisplayName), splits.FormatValue(p.split.Value), publicPoints(paid, true))
}
