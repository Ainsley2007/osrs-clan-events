package discord

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/pb"

	"github.com/bwmarrin/discordgo"
)

// pbBoardStore is the storage pbBoard needs.
type pbBoardStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	ActivePBCategories(ctx context.Context) ([]*database.PBCategory, error)
	PBRecordsByCategory(ctx context.Context, guildID, categorySlug string) ([]*database.PBRecord, error)
	PBGroupBundleMessage(ctx context.Context, guildID, groupName string) (*database.PBLeaderboardMessage, error)
	UpsertPBGroupBundleMessage(ctx context.Context, message *database.PBLeaderboardMessage) error
	ListPBGroupBundleMessagesByGuild(ctx context.Context, guildID string) ([]*database.PBLeaderboardMessage, error)
	DeletePBGroupBundleMessagesByGuild(ctx context.Context, guildID string) error
}

// pbBoard publishes PBs to Discord: the proof queue messages moderators
// react to, and the leaderboard group messages. It implements
// pb.ProofQueue.
type pbBoard struct {
	store   pbBoardStore
	session *discordgo.Session

	moderationMu                sync.Mutex
	guildRefreshLocks           map[string]*sync.Mutex
	leaderboardRefreshDebouncer *guildWorkDebouncer
	wg                          sync.WaitGroup // approval follow-ups
}

func newPBBoard(store pbBoardStore, session *discordgo.Session) *pbBoard {
	b := &pbBoard{
		store:   store,
		session: session,
	}
	b.leaderboardRefreshDebouncer = newGuildWorkDebouncer(pbLeaderboardRefreshDebounce, func(guildID string) {
		b.runDebouncedGuildLeaderboardRefresh(guildID)
	})
	return b
}

// PostForReview posts the submission to the proof queue channel with the
// approve and reject reactions. Failing to add a reaction is only logged.
func (b *pbBoard) PostForReview(channelID string, submission *database.PBSubmission, category *database.PBCategory) (string, error) {
	msg, err := b.session.ChannelMessageSendEmbed(channelID, b.buildSubmissionProofEmbed(submission, category))
	if err != nil {
		return "", err
	}
	if err := b.session.MessageReactionAdd(channelID, msg.ID, pb.ApproveEmoji); err != nil {
		log.Printf("failed to add approve reaction for pb submission %d: %v", submission.ID, err)
	}
	if err := b.session.MessageReactionAdd(channelID, msg.ID, pb.RejectEmoji); err != nil {
		log.Printf("failed to add reject reaction for pb submission %d: %v", submission.ID, err)
	}
	return msg.ID, nil
}

// RemoveReview deletes a proof queue message.
func (b *pbBoard) RemoveReview(channelID, messageID string) error {
	return b.session.ChannelMessageDelete(channelID, messageID)
}

type pbCategoryGroup struct {
	Name       string
	Order      int
	Categories []*database.PBCategory
	RulesOnly  bool
}

// RefreshGroupBundle redraws one leaderboard group's message.
func (b *pbBoard) RefreshGroupBundle(ctx context.Context, guildID, groupName string) error {
	guild, err := b.store.Guild(ctx, guildID)
	if err != nil {
		return fmt.Errorf("load guild settings: %w", err)
	}
	if guild.PBLeaderboardChannelID == "" {
		return fmt.Errorf("PB leaderboard channel is not configured")
	}

	groups, err := b.allLeaderboardGroups(ctx)
	if err != nil {
		return err
	}

	var group *pbCategoryGroup
	for _, candidate := range groups {
		if candidate.Name == groupName {
			group = candidate
			break
		}
	}
	if group == nil {
		return fmt.Errorf("pb group %q not found", groupName)
	}

	embeds, err := b.buildEmbedsForGroup(ctx, guildID, group)
	if err != nil {
		return err
	}

	now := clock.Now()
	state, err := b.store.PBGroupBundleMessage(ctx, guildID, groupName)
	if err != nil || state == nil {
		return b.GlobalRebuildGroupBundles(ctx, guildID)
	}

	if _, err := b.session.ChannelMessage(state.ChannelID, state.MessageID); err != nil {
		return b.GlobalRebuildGroupBundles(ctx, guildID)
	}

	content := b.buildGroupBundleContent(group.Name)
	if _, err := b.session.ChannelMessageEditComplex(&discordgo.MessageEdit{
		ID:      state.MessageID,
		Channel: state.ChannelID,
		Content: &content,
		Embeds:  &embeds,
	}); err != nil {
		return b.GlobalRebuildGroupBundles(ctx, guildID)
	}
	state.UpdatedAt = now
	if err := b.store.UpsertPBGroupBundleMessage(ctx, state); err != nil {
		return err
	}
	return b.refreshQuickLinksForGuild(ctx, guildID, guild.PBLeaderboardChannelID)
}

// RefreshAllGroupBundles redraws every leaderboard group's message. If an
// earlier rebuild stopped halfway, it posts the groups that are still missing.
func (b *pbBoard) RefreshAllGroupBundles(ctx context.Context, guildID string) error {
	guild, err := b.store.Guild(ctx, guildID)
	if err != nil {
		return fmt.Errorf("load guild settings: %w", err)
	}
	if guild.PBLeaderboardChannelID == "" {
		return fmt.Errorf("PB leaderboard channel is not configured")
	}

	groups, err := b.allLeaderboardGroups(ctx)
	if err != nil {
		return err
	}
	if len(groups) == 0 {
		return nil
	}

	states, err := b.store.ListPBGroupBundleMessagesByGuild(ctx, guildID)
	if err != nil {
		return err
	}
	stateByGroup := make(map[string]*database.PBLeaderboardMessage, len(states))
	for _, state := range states {
		if state == nil {
			continue
		}
		stateByGroup[state.GroupName] = state
	}

	for i, group := range groups {
		state := stateByGroup[group.Name]
		if state == nil && len(states) == i {
			return b.postGroupBundles(ctx, guildID, guild.PBLeaderboardChannelID, groups, groupMessageIDsFromStates(states))
		}
		if state == nil {
			return b.GlobalRebuildGroupBundles(ctx, guildID)
		}
		if _, err := b.session.ChannelMessage(state.ChannelID, state.MessageID); err != nil {
			return b.GlobalRebuildGroupBundles(ctx, guildID)
		}

		embeds, err := b.buildEmbedsForGroup(ctx, guildID, group)
		if err != nil {
			return err
		}
		content := b.buildGroupBundleContent(group.Name)
		if _, err := b.session.ChannelMessageEditComplex(&discordgo.MessageEdit{
			ID:      state.MessageID,
			Channel: state.ChannelID,
			Content: &content,
			Embeds:  &embeds,
		}); err != nil {
			return b.GlobalRebuildGroupBundles(ctx, guildID)
		}
		state.UpdatedAt = clock.Now()
		if err := b.store.UpsertPBGroupBundleMessage(ctx, state); err != nil {
			return err
		}
	}

	return b.refreshQuickLinksForGuild(ctx, guildID, guild.PBLeaderboardChannelID)
}

func (b *pbBoard) refreshQuickLinksForGuild(ctx context.Context, guildID, channelID string) error {
	groups, err := b.allLeaderboardGroups(ctx)
	if err != nil {
		return err
	}
	states, err := b.store.ListPBGroupBundleMessagesByGuild(ctx, guildID)
	if err != nil {
		return err
	}
	return b.syncQuickLinks(ctx, guildID, channelID, groups, groupMessageIDsFromStates(states))
}

// GlobalRebuildGroupBundles deletes the guild's leaderboard group messages
// and posts them again, in order.
func (b *pbBoard) GlobalRebuildGroupBundles(ctx context.Context, guildID string) error {
	guild, err := b.store.Guild(ctx, guildID)
	if err != nil {
		return fmt.Errorf("load guild settings: %w", err)
	}
	if guild.PBLeaderboardChannelID == "" {
		return fmt.Errorf("PB leaderboard channel is not configured")
	}

	states, err := b.store.ListPBGroupBundleMessagesByGuild(ctx, guildID)
	if err != nil {
		return err
	}

	for _, state := range states {
		if state == nil || state.MessageID == "" {
			continue
		}
		if err := b.session.ChannelMessageDelete(state.ChannelID, state.MessageID); err != nil {
			log.Printf("[Guild %s] Failed to delete old PB leaderboard message %s: %v", guildID, state.MessageID, err)
		}
	}

	if err := b.store.DeletePBGroupBundleMessagesByGuild(ctx, guildID); err != nil {
		return err
	}

	groups, err := b.allLeaderboardGroups(ctx)
	if err != nil {
		return err
	}
	return b.postGroupBundles(ctx, guildID, guild.PBLeaderboardChannelID, groups, make(map[string]string, len(groups)))
}

// postGroupBundles posts the groups that have no message in groupMessageIDs
// yet, in order, and then Quick Links.
func (b *pbBoard) postGroupBundles(ctx context.Context, guildID, channelID string, groups []*pbCategoryGroup, groupMessageIDs map[string]string) error {
	now := clock.Now()
	for _, group := range groups {
		if groupMessageIDs[group.Name] != "" {
			continue
		}
		embeds, err := b.buildEmbedsForGroup(ctx, guildID, group)
		if err != nil {
			return err
		}
		msg, err := b.session.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
			Content: b.buildGroupBundleContent(group.Name),
			Embeds:  embeds,
		})
		if err != nil {
			return fmt.Errorf("create pb group bundle %s: %w", group.Name, err)
		}
		groupMessageIDs[group.Name] = msg.ID
		// Save it even if ctx has timed out: the message exists on Discord.
		if err := b.store.UpsertPBGroupBundleMessage(context.WithoutCancel(ctx), &database.PBLeaderboardMessage{
			GuildID:   guildID,
			GroupName: group.Name,
			ChannelID: channelID,
			MessageID: msg.ID,
			UpdatedAt: now,
		}); err != nil {
			return err
		}
	}
	return b.syncQuickLinks(ctx, guildID, channelID, groups, groupMessageIDs)
}

func (b *pbBoard) allLeaderboardGroups(ctx context.Context) ([]*pbCategoryGroup, error) {
	categoryGroups, err := b.groupActiveCategories(ctx)
	if err != nil {
		return nil, err
	}
	return append([]*pbCategoryGroup{submissionRulesGroup()}, categoryGroups...), nil
}

func (b *pbBoard) buildEmbedsForGroup(ctx context.Context, guildID string, group *pbCategoryGroup) ([]*discordgo.MessageEmbed, error) {
	if group == nil {
		return nil, fmt.Errorf("pb group is required")
	}
	if group.RulesOnly {
		return []*discordgo.MessageEmbed{b.buildSubmissionRulesEmbed()}, nil
	}
	return b.buildGroupEmbeds(ctx, guildID, group.Categories)
}

func (b *pbBoard) buildGroupEmbeds(ctx context.Context, guildID string, categories []*database.PBCategory) ([]*discordgo.MessageEmbed, error) {
	embeds := make([]*discordgo.MessageEmbed, 0, len(categories))
	for _, category := range categories {
		records, err := b.store.PBRecordsByCategory(ctx, guildID, category.Slug)
		if err != nil {
			return nil, fmt.Errorf("load top pb records for %s: %w", category.Slug, err)
		}
		embeds = append(embeds, b.buildLeaderboardEmbed(category, records))
	}
	return embeds, nil
}

func (b *pbBoard) buildGroupBundleContent(groupName string) string {
	name := strings.TrimSpace(groupName)
	if strings.HasPrefix(name, "#") {
		return name
	}
	return "# " + name
}

func (b *pbBoard) groupActiveCategories(ctx context.Context) ([]*pbCategoryGroup, error) {
	categories, err := b.store.ActivePBCategories(ctx)
	if err != nil {
		return nil, fmt.Errorf("load pb categories: %w", err)
	}

	groupMap := make(map[string]*pbCategoryGroup)
	for _, category := range categories {
		if category == nil {
			continue
		}
		group := groupMap[category.GroupName]
		if group == nil {
			group = &pbCategoryGroup{
				Name:       category.GroupName,
				Order:      category.GroupOrder,
				Categories: make([]*database.PBCategory, 0, 1),
			}
			groupMap[category.GroupName] = group
		}
		if category.GroupOrder < group.Order {
			group.Order = category.GroupOrder
		}
		group.Categories = append(group.Categories, category)
	}

	groups := make([]*pbCategoryGroup, 0, len(groupMap))
	for _, group := range groupMap {
		sort.Slice(group.Categories, func(i, j int) bool {
			if group.Categories[i].DisplayOrder != group.Categories[j].DisplayOrder {
				return group.Categories[i].DisplayOrder < group.Categories[j].DisplayOrder
			}
			return group.Categories[i].Slug < group.Categories[j].Slug
		})
		groups = append(groups, group)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Order != groups[j].Order {
			return groups[i].Order < groups[j].Order
		}
		return groups[i].Name < groups[j].Name
	})

	return groups, nil
}

func (b *pbBoard) buildSubmissionProofEmbed(submission *database.PBSubmission, category *database.PBCategory) *discordgo.MessageEmbed {
	timeDisplay := "Not provided"
	if submission.TimeText != nil {
		timeDisplay = *submission.TimeText
	}

	return &discordgo.MessageEmbed{
		Title: "PB Submission Review",
		Description: fmt.Sprintf(
			"**Category:** %s\n**Players:** %s\n**Time:** %s\n**Submission ID:** `%d`\n\nReact with %s to accept or %s to reject.",
			category.DisplayName,
			pb.SubmissionLeaderboardDisplayName(submission),
			timeDisplay,
			submission.ID,
			pb.ApproveEmoji,
			pb.RejectEmoji,
		),
		Color:     0xF97316,
		Timestamp: submission.CreatedAt.Format(time.RFC3339),
		Image: &discordgo.MessageEmbedImage{
			URL: submission.ProofURL,
		},
	}
}

type pbLeaderboardRow struct {
	record *database.PBRecord
	place  int
}

func rankPBLeaderboardPlaceRows(records []*database.PBRecord) []pbLeaderboardRow {
	if len(records) == 0 {
		return nil
	}

	sorted := append([]*database.PBRecord(nil), records...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].TimeCentiseconds != sorted[j].TimeCentiseconds {
			return sorted[i].TimeCentiseconds < sorted[j].TimeCentiseconds
		}
		return sorted[i].UpdatedAt.Before(sorted[j].UpdatedAt)
	})

	rows := make([]pbLeaderboardRow, 0, len(sorted))
	place := 0
	var lastTime int64
	for _, record := range sorted {
		if record == nil {
			continue
		}
		if place == 0 || record.TimeCentiseconds != lastTime {
			place++
			if place > 3 {
				break
			}
			lastTime = record.TimeCentiseconds
		}
		rows = append(rows, pbLeaderboardRow{record: record, place: place})
	}
	return rows
}

func pbPlaceMedal(place int) string {
	switch place {
	case 1:
		return "🥇"
	case 2:
		return "🥈"
	case 3:
		return "🥉"
	default:
		return fmt.Sprintf("%d.", place)
	}
}

const (
	pbVacantPlaceTimeLabel   = "No record"
	pbVacantPlacePlayerLabel = "Vacant"
)

func pbVacantPlaceLine(place int) string {
	return fmt.Sprintf("%s - %s - %s\n", pbPlaceMedal(place), pbVacantPlaceTimeLabel, pbVacantPlacePlayerLabel)
}

func writeLeaderboardEmbedDescription(b *strings.Builder, rows []pbLeaderboardRow) {
	if len(rows) == 0 {
		b.WriteString("No approved PBs yet.\n\nSubmit your proof with `/submit-pb` to get on the board.")
		return
	}

	rowsByPlace := map[int][]pbLeaderboardRow{1: {}, 2: {}, 3: {}}
	for _, row := range rows {
		if row.place < 1 || row.place > 3 {
			continue
		}
		rowsByPlace[row.place] = append(rowsByPlace[row.place], row)
	}

	for place := 1; place <= 3; place++ {
		placeRows := rowsByPlace[place]
		if len(placeRows) == 0 {
			b.WriteString(pbVacantPlaceLine(place))
			continue
		}
		for _, row := range placeRows {
			b.WriteString(fmt.Sprintf(
				"%s - %s - [Proof](%s) - %s\n",
				pbPlaceMedal(row.place),
				row.record.TimeText,
				row.record.ProofURL,
				row.record.DisplayName,
			))
		}
	}
}

func (b *pbBoard) buildLeaderboardEmbed(category *database.PBCategory, records []*database.PBRecord) *discordgo.MessageEmbed {
	now := clock.Now()
	rows := rankPBLeaderboardPlaceRows(records)

	var description strings.Builder
	writeLeaderboardEmbedDescription(&description, rows)

	return &discordgo.MessageEmbed{
		Title:       category.DisplayName,
		Description: description.String(),
		Color:       0xF97316,
		Timestamp:   now.Format(time.RFC3339),
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Last updated",
		},
		Thumbnail: &discordgo.MessageEmbedThumbnail{
			URL: category.EmbedImageURL,
		},
	}
}

// MarkProofSubmissionAccepted clears the reactions on an approved
// submission's proof-queue message and edits it to show the approval.
func (b *pbBoard) MarkProofSubmissionAccepted(channelID string, result *pb.ModerationResult, reviewerDiscordID string, reviewedAt time.Time) error {
	if result == nil || result.Submission == nil || result.Category == nil {
		return nil
	}
	if result.Submission.ProofMessageID == nil {
		return nil
	}

	messageID := *result.Submission.ProofMessageID
	if err := b.session.MessageReactionsRemoveAll(channelID, messageID); err != nil {
		log.Printf("failed to clear reactions for accepted pb submission %d: %v", result.Submission.ID, err)
	}

	timeDisplay := "Not provided"
	if result.Submission.TimeText != nil {
		timeDisplay = *result.Submission.TimeText
	}

	reviewerName := reviewerDiscordID
	if reviewer, err := b.session.User(reviewerDiscordID); err == nil && reviewer != nil && reviewer.Username != "" {
		reviewerName = reviewer.Username
	}

	improvementText := "Accepted and applied as fastest PB."

	embed := &discordgo.MessageEmbed{
		Title: "PB Submission Reviewed",
		Description: fmt.Sprintf(
			"**Status:** Reviewed (Accepted)\n**Result:** %s\n\n**Category:** %s\n**Players:** %s\n**Time:** %s\n**Submission ID:** `%d`\n**Reviewed by:** %s",
			improvementText,
			result.Category.DisplayName,
			pb.SubmissionLeaderboardDisplayName(result.Submission),
			timeDisplay,
			result.Submission.ID,
			reviewerName,
		),
		Color:     0x22C55E,
		Timestamp: reviewedAt.UTC().Format(time.RFC3339),
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Review finalized",
		},
		Image: &discordgo.MessageEmbedImage{
			URL: result.Submission.ProofURL,
		},
	}

	if _, err := b.session.ChannelMessageEditEmbed(channelID, messageID, embed); err != nil {
		return fmt.Errorf("update accepted proof message: %w", err)
	}

	return nil
}
