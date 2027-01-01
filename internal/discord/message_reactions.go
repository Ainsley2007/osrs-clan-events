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
	// postTimeout limits how long the bot tries to change the post of a reviewed
	// proof. The next click on the post does it after all.
	postTimeout     = time.Minute
	reactionTimeout = 10 * time.Second

	colorWaiting = 0xF97316
	maxCardTitle = 256
)

// proof is something in the proof queue that an admin approves or rejects.
type proof interface {
	status() database.PBSubmissionStatus
	// labels name it in the admin log.
	labels() proofLabels
	approve(ctx context.Context, adminID string) (*approval, error)
	reject(ctx context.Context, adminID string) error
	// rejection returns who hears in private that it was rejected, and the card.
	rejection() (members []database.ProofMember, card *discordgo.MessageEmbed)
	// reviewer is the ID of who decided.
	reviewer() string
	// approvedEarlier returns what an earlier approval changed.
	approvedEarlier(ctx context.Context) (*approval, error)
}

type proofLabels struct {
	kind  string // "PB"
	name  string // may be empty
	value string // the time, or what the drop is worth
	names string // mentions of who took part
	owner string // mention of who sent it in
}

// title writes "**PB approved: TFA Duo** · 01:50.00".
func (l proofLabels) title(what string) string {
	if l.name != "" {
		what += ": " + escapeMarkdown(l.name)
	}
	return joinParts("**"+what+"**", l.value)
}

// short writes "**TFA Duo** · 01:50.00" for a PB. Only a drop split needs its kind.
func (l proofLabels) short() string {
	if l.kind == "PB" {
		return joinParts("**"+escapeMarkdown(l.name)+"**", l.value)
	}
	return l.title(l.kind)
}

// approval is what an approved proof changes on Discord.
type approval struct {
	card   *discordgo.MessageEmbed // replaces the one of the post
	points string                  // lines for the admins: who got how many, or why nobody
	award  *database.AwardResult
	// private are the messages to the team; an earlier approval has none.
	private []privateResult
}

func (a *approval) isPaid() bool {
	return paidAnyone(a.award.Members)
}

func paidAnyone(members []database.MemberAward) bool {
	return slices.ContainsFunc(members, func(m database.MemberAward) bool { return m.Points > 0 })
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
// wait for each other. The post changes last and only when the admin log needs
// nothing more, so a post that still looks like it waits is the sign that
// something is not finished: the next click on it does the rest.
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
	waiting, stopWaiting := context.WithCancel(ctx)
	defer stopWaiting()
	defer context.AfterFunc(b.running, stopWaiting)()
	unlock, err := b.reviewLocks.lock(waiting, messageID)
	if err != nil {
		log.Printf("[Guild %s] The %s of %s on message %s had to wait too long", guildID, emoji, adminID, messageID)
		return
	}
	defer unlock()
	ctx, cancel = cmdContext() // the wait may have used up the time
	defer cancel()

	proof, err := b.findProof(ctx, guildID, messageID)
	if errors.Is(err, database.ErrNotFound) {
		return
	}
	var approved *approval
	var labels proofLabels
	if err == nil {
		labels = proof.labels()
		if proof.status() != database.PBSubmissionPending {
			b.finishReview(ctx, guildID, channelID, messageID, proof)
			return
		}
		if emoji == pb.ApproveEmoji {
			approved, err = proof.approve(ctx, adminID)
		} else {
			err = proof.reject(ctx, adminID)
		}
	}

	switch {
	case err != nil:
		log.Printf("[Guild %s] The %s of %s on message %s did not count: %v", guildID, emoji, adminID, messageID, err)
		b.takeOffReaction(channelID, messageID, emoji, adminID)
		b.logReview(ctx, guildID, notCountedText(emoji, labels, err, discordMessageJumpURL(guildID, channelID, messageID)), colorProblem)
	case approved == nil:
		log.Printf("[Guild %s] %s rejected message %s", guildID, adminID, messageID)
		members, card := proof.rejection()
		b.tellRejected(guildID, members, card)
		if b.logReview(ctx, guildID, rejectedText(labels, adminID, false), colorProblem) {
			b.removePost(channelID, messageID)
		}
	default:
		log.Printf("[Guild %s] %s approved message %s", guildID, adminID, messageID)
		b.tellApproved(guildID, approved.private)
		logged := b.logReview(ctx, guildID, approvedText(labels, approved.points, adminID, false), colorSolved)
		if approved.award.RankChanged {
			b.ranks.publishSoon() // after the line about the points, which is the reason for the post
		}
		if approved.isPaid() {
			b.leaderboardService.refreshSoon(guildID)
		}
		if logged {
			b.showApproved(channelID, messageID, approved.card)
		}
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

func approvedText(proof proofLabels, points, reviewerID string, late bool) string {
	return fmt.Sprintf("%s %s\n%s\nApproved by %s", pb.ApproveEmoji, proof.title(proof.kind+" approved"), points, reviewerLabel(reviewerID, late))
}

func rejectedText(proof proofLabels, reviewerID string, late bool) string {
	return fmt.Sprintf("%s %s\n%s\nRejected by %s", pb.RejectEmoji, proof.title(proof.kind+" rejected"), proof.names, reviewerLabel(reviewerID, late))
}

// notCountedText tells why the click of an admin changed nothing. proof is empty
// if the bot could not find out what the post is about.
func notCountedText(emoji string, proof proofLabels, err error, postURL string) string {
	what := "Not approved"
	if emoji == pb.RejectEmoji {
		what = "Not rejected"
	}
	if proof.name == "" {
		proof.name = proof.kind
	}
	return fmt.Sprintf("⚠️ %s\n%s\n[Open the post](%s)", proof.title(what), whyNotCounted(err, proof.owner), postURL)
}

func whyNotCounted(err error, owner string) string {
	switch {
	case pb.IsAlreadyReviewed(err):
		return "It was reviewed already"
	case pb.IsSubmissionNotImproving(err):
		return owner + " has a faster PB already. Reject it with " + pb.RejectEmoji
	case errors.Is(err, proofstorage.ErrUnavailableProof):
		return "The screenshot could not be stored. Try again later, or reject it with " + pb.RejectEmoji
	}
	return "Something went wrong in the bot. Try again"
}

func reviewerLabel(id string, late bool) string {
	label := "the bot"
	if id != "" && id != database.SystemReviewerID {
		label = "<@" + id + ">"
	}
	if late {
		label += ", earlier"
	}
	return label
}

// finishReview does what is left of an earlier decision, if the post still looks
// like it waits: the bot stopped, or Discord did not take the line for the
// admins or the change of the post. It never decides or pays.
func (b *Bot) finishReview(ctx context.Context, guildID, channelID, messageID string, proof proof) {
	var message *discordgo.Message
	err := b.insist(ctx, discordgo.EndpointChannelMessage(channelID, ""), func() (err error) {
		message, err = b.api.message(ctx, channelID, messageID)
		return err
	})
	if err != nil {
		if !isGoneErr(err) {
			log.Printf("Failed to look at the reviewed post %s: %v", messageID, err)
		}
		return
	}
	if proof.status() == database.PBSubmissionRejected {
		if b.logReview(ctx, guildID, rejectedText(proof.labels(), proof.reviewer(), true), colorProblem) {
			b.removePost(channelID, messageID)
		}
		return
	}
	if showsApproved(message) {
		if hasOwnReviewReaction(message) { // clearing them failed
			b.clearReactions(channelID, messageID)
		}
		return
	}
	approved, err := proof.approvedEarlier(ctx)
	if err != nil {
		log.Printf("Failed to load an approved proof for message %s: %v", messageID, err)
		return
	}
	if b.logReview(ctx, guildID, approvedText(proof.labels(), approved.points, proof.reviewer(), true), colorSolved) {
		b.showApproved(channelID, messageID, approved.card)
	}
}

// oldApprovedTitle is the title that the first version gave to the card of an
// approved PB.
const oldApprovedTitle = "PB Submission Reviewed"

// showsApproved reports whether a post in the proof queue is that of an approved
// proof, in the look of any version. One version left a line without a card.
func showsApproved(message *discordgo.Message) bool {
	if len(message.Embeds) == 0 {
		return true
	}
	title := message.Embeds[0].Title
	return title == oldApprovedTitle || strings.HasPrefix(title, pb.ApproveEmoji)
}

// hasOwnReviewReaction reports whether the ✅ or ❌ of the bot is on a message.
func hasOwnReviewReaction(message *discordgo.Message) bool {
	return slices.ContainsFunc(message.Reactions, func(r *discordgo.MessageReactions) bool {
		return r.Me && r.Emoji != nil && (r.Emoji.Name == pb.ApproveEmoji || r.Emoji.Name == pb.RejectEmoji)
	})
}

func (b *Bot) removePost(channelID, messageID string) {
	ctx, cancel := context.WithTimeout(context.Background(), postTimeout)
	defer cancel()
	err := b.insist(ctx, discordgo.EndpointChannelMessage(channelID, "")+"#delete", func() error {
		return b.api.deleteMessage(ctx, channelID, messageID)
	})
	if err != nil && !isGoneErr(err) {
		log.Printf("Failed to delete rejected proof message %s: %v", messageID, err)
	}
}

// showApproved gives the post of an approved proof its last card and takes the
// reactions off.
func (b *Bot) showApproved(channelID, messageID string, card *discordgo.MessageEmbed) {
	ctx, cancel := context.WithTimeout(context.Background(), postTimeout)
	defer cancel()
	err := b.insist(ctx, discordgo.EndpointChannelMessage(channelID, ""), func() error {
		return b.api.edit(ctx, channelID, messageID, "", []*discordgo.MessageEmbed{card}, nil)
	})
	if err != nil {
		log.Printf("Failed to change approved proof message %s: %v", messageID, err)
		return
	}
	b.clearReactions(channelID, messageID)
}

func (b *Bot) clearReactions(channelID, messageID string) {
	ctx, cancel := context.WithTimeout(context.Background(), postTimeout)
	defer cancel()
	err := b.insist(ctx, discordgo.EndpointMessageReactionsAll(channelID, ""), func() error {
		return b.api.clearReactions(ctx, channelID, messageID)
	})
	if err != nil {
		log.Printf("Failed to clear the reactions on message %s: %v", messageID, err)
	}
}

func (b *Bot) takeOffReaction(channelID, messageID, emoji, userID string) {
	ctx, cancel := context.WithTimeout(context.Background(), reactionTimeout)
	defer cancel()
	err := b.insist(ctx, discordgo.EndpointMessageReaction(channelID, "", "", ""), func() error {
		return b.api.removeReaction(ctx, channelID, messageID, emoji, userID)
	})
	if err != nil {
		log.Printf("Failed to take off a reaction on message %s: %v", messageID, err)
	}
}

// waitingCard is the card of a proof that an admin has to look at.
func waitingCard(title, text, screenshotURL string) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{
		Title:       truncateRunes("⏳ "+title, maxCardTitle),
		Description: text,
		Color:       colorWaiting,
		Image:       &discordgo.MessageEmbedImage{URL: screenshotURL},
		Footer:      &discordgo.MessageEmbedFooter{Text: fmt.Sprintf("Admins: %s approves, %s rejects", pb.ApproveEmoji, pb.RejectEmoji)},
	}
}

// approvedCard replaces it after the approval. points is empty if nobody got any.
func approvedCard(title, names, points, screenshotURL string) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{
		Title:       truncateRunes(pb.ApproveEmoji+" "+title, maxCardTitle),
		Description: joinParts(names, points),
		Color:       colorSolved,
		Image:       &discordgo.MessageEmbedImage{URL: screenshotURL},
	}
}

// joinParts puts a dot between the parts that are not empty.
func joinParts(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(part string) bool { return part == "" }), " · ")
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

func (p *pbProof) labels() proofLabels {
	return proofLabels{
		kind:  "PB",
		name:  p.category.DisplayName,
		value: derefString(p.submission.TimeText),
		names: mentions(pb.Members(p.submission)),
		owner: memberLabel(p.submission.DiscordUserID),
	}
}

func (p *pbProof) approve(ctx context.Context, adminID string) (*approval, error) {
	absent, err := p.bot.members.absent(ctx, p.submission.GuildID, pb.Members(p.submission))
	if err != nil {
		return nil, err
	}
	result, err := p.bot.pbService.HandleApproval(ctx, p.submission.GuildID, *p.submission.ProofMessageID, adminID, absent...)
	if err != nil {
		return nil, err
	}
	p.submission = result.Submission
	p.bot.pbBoard.refreshSoon(p.submission.GuildID)
	return &approval{
		card:    p.card(result.Place, result.Award.Members),
		points:  p.pointsForAdmins(result),
		award:   result.Award,
		private: p.privateResults(result, absent),
	}, nil
}

func (p *pbProof) pointsForAdmins(result *pb.ModerationResult) string {
	if competition.PBPoints(result.Place) == 0 {
		return mentions(pb.Members(p.submission)) + ": no points, not in the top 3"
	}
	return adminPoints(result.Award.Members) + p.unknownTeammates()
}

func (p *pbProof) unknownTeammates() string {
	if !pb.HasUnknownTeammates(p.submission) {
		return ""
	}
	return "\nThe teammates get nothing: the bot did not store who they are"
}

func (p *pbProof) reject(ctx context.Context, adminID string) error {
	_, err := p.bot.pbService.HandleRejection(ctx, p.submission.GuildID, *p.submission.ProofMessageID, adminID)
	return err
}

func (p *pbProof) rejection() ([]database.ProofMember, *discordgo.MessageEmbed) {
	return pb.Members(p.submission), rejectedPrivately("PB", pbLine(p.submission, p.category))
}

func (p *pbProof) reviewer() string { return derefString(p.submission.ReviewedByDiscordID) }

func (p *pbProof) approvedEarlier(ctx context.Context) (*approval, error) {
	paid, err := p.bot.pbService.Paid(ctx, p.submission)
	if err != nil {
		return nil, err
	}
	earlier := &approval{card: p.card(0, paid), points: earlierPoints(paid)} // the place of that moment is not stored
	if paidAnyone(paid) {
		earlier.points += p.unknownTeammates()
	}
	return earlier, nil
}

func (p *pbProof) card(place int, paid []database.MemberAward) *discordgo.MessageEmbed {
	points := publicPoints(paid, !pb.HasUnknownTeammates(p.submission))
	if points != "" && place != 0 {
		points = pbPlaceMedal(place) + " " + points
	}
	return approvedCard(pbTitle(p.submission, p.category), pbNames(p.submission), points, p.submission.ProofURL)
}

func pbTitle(submission *database.PBSubmission, category *database.PBCategory) string {
	return joinParts(category.DisplayName, derefString(submission.TimeText))
}

// pbLine tells a member which PB a message is about.
func pbLine(submission *database.PBSubmission, category *database.PBCategory) string {
	return joinParts("**"+category.DisplayName+"**", derefString(submission.TimeText), pbNames(submission))
}

func pbNames(submission *database.PBSubmission) string {
	return escapeMarkdown(pb.SubmissionLeaderboardDisplayName(submission))
}
