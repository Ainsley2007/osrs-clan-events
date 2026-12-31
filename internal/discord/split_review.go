package discord

import (
	"context"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/splits"

	"github.com/bwmarrin/discordgo"
)

// PostSplitForReview posts a split to the proof queue channel with the approve
// and reject reactions.
func (b *pbBoard) PostSplitForReview(channelID string, split *database.Split) (string, error) {
	return b.postForReview(channelID, waitingCard(splitTitle(split), joinParts(escapeMarkdown(split.Member.DisplayName), splitValue(split)), split.ProofURL))
}

// splitProof is a drop split in the proof queue.
type splitProof struct {
	bot   *Bot
	split *database.Split
}

func (p *splitProof) status() database.PBSubmissionStatus { return p.split.Status }

func (p *splitProof) labels() proofLabels {
	sender := memberLabel(p.split.Member.DiscordUserID)
	return proofLabels{kind: "Drop split", name: p.split.DropName, value: splits.FormatValue(p.split.Value), names: sender, owner: sender}
}

func (p *splitProof) approve(ctx context.Context, adminID string) (*approval, error) {
	absent, err := p.bot.members.absent(ctx, p.split.GuildID, []database.ProofMember{p.split.Member})
	if err != nil {
		return nil, err
	}
	award, err := p.bot.splitService.Approve(ctx, p.split, adminID, absent...)
	if err != nil {
		return nil, err
	}
	return &approval{card: p.card(award.Members), points: p.pointsForAdmins(award.Members, adminPoints), award: award, private: p.privateResults(award.Members)}, nil
}

// pointsForAdmins has lines for the admins, also about a split that was sent in
// when the minimum was lower.
func (p *splitProof) pointsForAdmins(paid []database.MemberAward, lines func([]database.MemberAward) string) string {
	if competition.SplitPoints(p.split.Value) == 0 && !paidAnyone(paid) {
		return memberLabel(p.split.Member.DiscordUserID) + ": nothing, " + belowSplitMinimum()
	}
	return lines(paid)
}

func belowSplitMinimum() string {
	return "a split starts at " + splits.FormatValue(competition.SplitMinimum)
}

func (p *splitProof) reject(ctx context.Context, adminID string) error {
	return p.bot.splitService.Reject(ctx, p.split, adminID)
}

func (p *splitProof) rejection() ([]database.ProofMember, *discordgo.MessageEmbed) {
	return []database.ProofMember{p.split.Member}, rejectedPrivately("split", p.line())
}

func (p *splitProof) reviewer() string { return p.split.ReviewedBy }

func (p *splitProof) approvedEarlier(ctx context.Context) (*approval, error) {
	paid, err := p.bot.splitService.Paid(ctx, p.split)
	if err != nil {
		return nil, err
	}
	return &approval{card: p.card(paid), points: p.pointsForAdmins(paid, earlierPoints)}, nil
}

func (p *splitProof) card(paid []database.MemberAward) *discordgo.MessageEmbed {
	return approvedCard(joinParts(splitTitle(p.split), splits.FormatValue(p.split.Value)), escapeMarkdown(p.split.Member.DisplayName), publicPoints(paid, true), p.split.ProofURL)
}
