package discord

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"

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
// pb.ProofQueue and splits.ProofQueue.
type pbBoard struct {
	store    pbBoardStore
	session  *discordgo.Session
	api      api
	problems *problemLog

	moderationMu                sync.Mutex
	guildRefreshLocks           map[string]*sync.Mutex
	leaderboardRefreshDebouncer *guildWorkDebouncer
}

func newPBBoard(store pbBoardStore, api api, problems *problemLog) *pbBoard {
	b := &pbBoard{
		store:    store,
		session:  api.session,
		api:      api,
		problems: problems,
	}
	b.leaderboardRefreshDebouncer = newGuildWorkDebouncer(pbLeaderboardRefreshDebounce, func(guildID string) {
		b.runDebouncedGuildLeaderboardRefresh(guildID)
	})
	return b
}

// PostForReview posts the submission to the proof queue channel with the
// approve and reject reactions. Failing to add a reaction is only logged.
func (b *pbBoard) PostForReview(channelID string, submission *database.PBSubmission, category *database.PBCategory) (string, error) {
	return b.postForReview(channelID, b.buildSubmissionProofEmbed(submission, category))
}

func (b *pbBoard) postForReview(channelID string, embed *discordgo.MessageEmbed) (string, error) {
	msg, err := b.session.ChannelMessageSendEmbed(channelID, embed)
	if err != nil {
		return "", &apiError{err}
	}
	for _, emoji := range []string{pb.ApproveEmoji, pb.RejectEmoji} {
		if err := b.session.MessageReactionAdd(channelID, msg.ID, emoji); err != nil {
			log.Printf("Failed to add the reaction %s to proof message %s: %v", emoji, msg.ID, err)
		}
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
	if errors.Is(err, database.ErrNotFound) {
		return b.GlobalRebuildGroupBundles(ctx, guildID)
	}
	if err != nil {
		return err
	}
	if err := b.editGroupBundle(state, embeds); isGoneErr(err) {
		return b.GlobalRebuildGroupBundles(ctx, guildID)
	} else if err != nil {
		return err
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

		embeds, err := b.buildEmbedsForGroup(ctx, guildID, group)
		if err != nil {
			return err
		}
		if err := b.editGroupBundle(state, embeds); isGoneErr(err) {
			return b.GlobalRebuildGroupBundles(ctx, guildID)
		} else if err != nil {
			return err
		}
		state.UpdatedAt = clock.Now()
		if err := b.store.UpsertPBGroupBundleMessage(ctx, state); err != nil {
			return err
		}
	}

	return b.refreshQuickLinksForGuild(ctx, guildID, guild.PBLeaderboardChannelID)
}

func (b *pbBoard) editGroupBundle(state *database.PBLeaderboardMessage, embeds []*discordgo.MessageEmbed) error {
	content := b.buildGroupBundleContent(state.GroupName)
	if _, err := b.session.ChannelMessageEditComplex(&discordgo.MessageEdit{
		ID:      state.MessageID,
		Channel: state.ChannelID,
		Content: &content,
		Embeds:  &embeds,
	}); err != nil {
		return fmt.Errorf("update the %s board: %w", groupTitle(state.GroupName), &apiError{err})
	}
	return nil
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
		if err := b.session.ChannelMessageDelete(state.ChannelID, state.MessageID); err != nil && !isGoneErr(err) {
			return fmt.Errorf("delete the old %s board: %w", groupTitle(state.GroupName), &apiError{err})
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
			return fmt.Errorf("post the %s board: %w", groupTitle(group.Name), &apiError{err})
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

// groupTitle is how members see a group. The name of the rules differs from the
// one under which their message is stored.
func groupTitle(groupName string) string {
	if groupName == pb.SubmissionRulesGroupName {
		return "PB rules"
	}
	return groupName
}

func (b *pbBoard) buildGroupBundleContent(groupName string) string {
	name := strings.TrimSpace(groupTitle(groupName))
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
	text := pbNames(submission)
	if pb.MissesTeammates(submission, category) {
		text += "\n⚠️ No teammates tagged"
	}
	return waitingCard(pbTitle(submission, category), text, submission.ProofURL)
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

func leaderboardText(rows []pb.PlacedRecord) string {
	if len(rows) == 0 {
		return "Nobody yet. Send in yours with `/submit-pb`"
	}
	var lines []string
	for place := 1; place <= 3; place++ {
		vacant := true
		for _, row := range rows {
			if row.Place == place {
				vacant = false
				lines = append(lines, fmt.Sprintf("%s **%s** · %s · [proof](%s)",
					pbPlaceMedal(place), row.Record.TimeText, escapeMarkdown(row.Record.DisplayName), row.Record.ProofURL))
			}
		}
		if vacant {
			lines = append(lines, pbPlaceMedal(place)+" nobody yet")
		}
	}
	return strings.Join(lines, "\n")
}

func (b *pbBoard) buildLeaderboardEmbed(category *database.PBCategory, records []*database.PBRecord) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{
		Title:       category.DisplayName,
		Description: leaderboardText(pb.RankBoard(records)),
		Color:       0xF97316,
		Thumbnail: &discordgo.MessageEmbedThumbnail{
			URL: category.EmbedImageURL,
		},
	}
}
