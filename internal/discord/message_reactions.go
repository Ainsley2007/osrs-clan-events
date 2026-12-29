package discord

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/pb"
	"osrs-events/internal/proofstorage"

	"github.com/bwmarrin/discordgo"
)

const (
	// afterReviewTimeout limits what Discord must still hear about a decision.
	afterReviewTimeout = time.Minute
	shrinkRetryWait    = 5 * time.Second
)

// proof is something in the proof queue that an admin approves or rejects.
type proof interface {
	status() database.PBSubmissionStatus
	// describe tells the admins what it is and whose.
	describe() string
	approve(ctx context.Context, adminID string) (*approval, error)
	reject(ctx context.Context, adminID string) error
	// approvedLine replaces the post of a proof that was approved earlier.
	approvedLine(ctx context.Context) (string, error)
}

// approval is what an approved proof changes on Discord.
type approval struct {
	line   string // replaces the post
	points string // for the admins: who got how many, or why nobody
	award  *database.AwardResult
}

func (a *approval) isPaid() bool {
	return slices.ContainsFunc(a.award.Members, func(m database.MemberAward) bool { return m.Points > 0 })
}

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
	b.wg.Go(func() { b.review(event.GuildID, event.ChannelID, event.MessageID, event.UserID, emoji) })
}

// review does what an admin decided with a reaction. Clicks on the same post
// wait for each other.
func (b *Bot) review(guildID, channelID, messageID, adminID, emoji string) {
	ctx, cancel := cmdContext()
	defer cancel()
	guild, err := b.pbBoard.store.Guild(ctx, guildID)
	if err != nil {
		log.Printf("[Guild %s] Failed to load guild for a reaction: %v", guildID, err)
		return
	}
	if guild.PBProofsChannelID == "" || guild.PBProofsChannelID != channelID {
		return
	}
	unlock, err := b.reviewLocks.lock(ctx, messageID)
	if err != nil {
		log.Printf("[Guild %s] The %s of %s on message %s had to wait too long", guildID, emoji, adminID, messageID)
		return
	}
	defer unlock()

	proof, err := b.findProof(ctx, guildID, messageID)
	if errors.Is(err, database.ErrNotFound) {
		return
	}
	var approved *approval
	what := "a post"
	if err == nil {
		what = proof.describe()
		if proof.status() != database.PBSubmissionPending {
			b.finishReview(channelID, messageID, proof)
			return
		}
		if emoji == pb.ApproveEmoji {
			approved, err = proof.approve(ctx, adminID)
		} else {
			err = proof.reject(ctx, adminID)
		}
	}

	// The decision may have used up its time.
	ctx, cancel = context.WithTimeout(context.Background(), afterReviewTimeout)
	defer cancel()
	switch {
	case err != nil:
		log.Printf("[Guild %s] The %s of %s on message %s did not count: %v", guildID, emoji, adminID, messageID, err)
		if err := b.session.MessageReactionRemove(channelID, messageID, emoji, adminID); err != nil {
			log.Printf("Failed to take off a reaction on message %s: %v", messageID, err)
		}
		b.logAction(ctx, guildID, fmt.Sprintf("⚠️ The %s of <@%s> did not count for %s: %s. [Open the post](%s)",
			emoji, adminID, what, whyNotCounted(err), discordMessageJumpURL(guildID, channelID, messageID)))
	case approved == nil:
		log.Printf("[Guild %s] %s rejected message %s", guildID, adminID, messageID)
		b.removePost(channelID, messageID)
		b.logAction(ctx, guildID, fmt.Sprintf("❌ <@%s> rejected %s.", adminID, what))
	default:
		log.Printf("[Guild %s] %s approved message %s", guildID, adminID, messageID)
		b.logAction(ctx, guildID, fmt.Sprintf("✅ <@%s> approved %s: %s.", adminID, what, approved.points))
		if approved.award.RankChanged {
			b.ranks.publishSoon() // after the line about the points, which is the reason for the post
		}
		if approved.isPaid() {
			b.leaderboardService.refreshSoon(guildID)
		}
		b.shrinkPost(ctx, channelID, messageID, approved.line)
	}
}

func (b *Bot) findProof(ctx context.Context, guildID, messageID string) (proof, error) {
	submission, category, err := b.pbService.SubmissionByProofMessage(ctx, guildID, messageID)
	if err == nil {
		return &pbProof{bot: b, submission: submission, category: category}, nil
	}
	if !errors.Is(err, database.ErrNotFound) {
		return nil, err
	}
	split, err := b.splitService.ByProofMessage(ctx, guildID, messageID)
	if err != nil {
		return nil, err
	}
	return &splitProof{bot: b, split: split}, nil
}

func whyNotCounted(err error) string {
	switch {
	case pb.IsAlreadyReviewed(err):
		return "it was reviewed already"
	case pb.IsSubmissionNotImproving(err):
		return "the time is not faster any more than the PB they have now. Reject it with " + pb.RejectEmoji
	case errors.Is(err, proofstorage.ErrUnavailableProof):
		return "the screenshot could not be stored. Try again later, or reject it with " + pb.RejectEmoji
	}
	return "something went wrong in the bot. Try again"
}

// finishReview changes the post of a reviewed proof that still looks like it
// waits, because the bot stopped right after the decision.
func (b *Bot) finishReview(channelID, messageID string, proof proof) {
	ctx, cancel := context.WithTimeout(context.Background(), afterReviewTimeout)
	defer cancel()
	if proof.status() == database.PBSubmissionRejected {
		b.removePost(channelID, messageID)
		return
	}
	message, err := b.api.message(ctx, channelID, messageID)
	if err != nil || len(message.Embeds) == 0 {
		return
	}
	line, err := proof.approvedLine(ctx)
	if err != nil {
		log.Printf("Failed to load an approved proof for message %s: %v", messageID, err)
		return
	}
	b.shrinkPost(ctx, channelID, messageID, line)
}

func (b *Bot) removePost(channelID, messageID string) {
	if err := b.session.ChannelMessageDelete(channelID, messageID); err != nil {
		log.Printf("Failed to delete rejected proof message %s: %v", messageID, err)
	}
}

// shrinkPost replaces the post of an approved proof by one line without
// reactions. It keeps trying, because many approvals in a row run into the rate
// limit of the channel.
func (b *Bot) shrinkPost(ctx context.Context, channelID, messageID, line string) {
	for {
		err := b.api.edit(ctx, channelID, messageID, line, nil)
		if err == nil {
			break
		}
		if isRefused(err) || ctx.Err() != nil || sleep(b.running, shrinkRetryWait) != nil {
			log.Printf("Failed to shrink approved proof message %s: %v", messageID, err)
			return
		}
	}
	if err := b.session.MessageReactionsRemoveAll(channelID, messageID, discordgo.WithContext(ctx)); err != nil {
		log.Printf("Failed to clear the reactions on message %s: %v", messageID, err)
	}
}

// approvedProofLine is what stays in the proof queue: the title and the parts
// that are not empty.
func approvedProofLine(title, proofURL string, parts ...string) string {
	line := []string{"✅ **" + title + "**"}
	for _, part := range parts {
		if part != "" {
			line = append(line, part)
		}
	}
	if proofURL != "" {
		// The angle brackets keep Discord from showing the picture under the line.
		line = append(line, "[screenshot](<"+proofURL+">)")
	}
	return strings.Join(line, " · ")
}

// derefString returns *p, or "" when p is nil.
func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// pbProof is a PB in the proof queue.
type pbProof struct {
	bot        *Bot
	submission *database.PBSubmission
	category   *database.PBCategory
}

func (p *pbProof) status() database.PBSubmissionStatus { return p.submission.Status }

func (p *pbProof) describe() string {
	return fmt.Sprintf("the PB **%s** · %s of %s", p.category.DisplayName, derefString(p.submission.TimeText), mentions(pb.Members(p.submission)))
}

func (p *pbProof) approve(ctx context.Context, adminID string) (*approval, error) {
	result, err := p.bot.pbService.HandleApproval(ctx, p.submission.GuildID, *p.submission.ProofMessageID, adminID)
	if err != nil {
		return nil, err
	}
	p.submission = result.Submission
	p.bot.pbBoard.refreshSoon(p.submission.GuildID)
	return &approval{line: p.line(result.Place, result.Award.Members), points: p.pointsForAdmins(result), award: result.Award}, nil
}

func (p *pbProof) pointsForAdmins(result *pb.ModerationResult) string {
	switch {
	case !result.Pays:
		return p.bot.whyBeforeStart()
	case competition.PBPoints(result.Place) == 0:
		return "no points, because it is not in the top 3"
	}
	points := adminPoints(result.Award.Members)
	if pb.HasUnknownTeammates(p.submission) {
		points += ". The teammates get nothing, because the bot did not store who they are when this was sent in"
	}
	return points
}

func (p *pbProof) reject(ctx context.Context, adminID string) error {
	_, err := p.bot.pbService.HandleRejection(ctx, p.submission.GuildID, *p.submission.ProofMessageID, adminID)
	return err
}

func (p *pbProof) approvedLine(ctx context.Context) (string, error) {
	paid, err := p.bot.pbService.Paid(ctx, p.submission)
	if err != nil {
		return "", err
	}
	return p.line(0, paid), nil // the place of that moment is not stored
}

func (p *pbProof) line(place int, paid []database.MemberAward) string {
	points := publicPoints(paid, !pb.HasUnknownTeammates(p.submission))
	if points != "" && place != 0 {
		points = pbPlaceMedal(place) + " " + points
	}
	return approvedProofLine(p.category.DisplayName, p.submission.ProofURL,
		escapeMarkdown(pb.SubmissionLeaderboardDisplayName(p.submission)), derefString(p.submission.TimeText), points)
}
