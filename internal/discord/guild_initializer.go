package discord

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"

	"osrs-events/internal/database"
	"osrs-events/internal/pb"

	"github.com/bwmarrin/discordgo"
)

const (
	categoryName      = "╔═══Clan Competition═══╗"
	eventsName        = "📊・leaderboards"
	voteName          = "🗳️・weekly-vote"
	proofsName        = "📸・pbs-and-splits"
	pbLeaderboardName = "🏅・pb-leaderboard"
)

// oldChannelNames are the names that earlier versions gave to a channel or to
// the category.
var oldChannelNames = map[string][]string{
	categoryName:      {"Clan Events"},
	eventsName:        {"events", "weekly-boss-and-skill"},
	proofsName:        {"submissions", "pb-and-split-proofs", "pb-proofs", "📸・pb-proofs"},
	pbLeaderboardName: {"pb-leaderboard"},
}

// guildInitializer keeps the category, the channels and the messages of the
// bot in a guild.
type guildInitializer struct {
	api        api
	store      guildInitializerStore
	eventBoard *eventBoard
	pbService  pbBundleRefresher
	votes      pollChannels
	problems   *problemLog
	locks      *guildLocks

	mu        sync.Mutex
	removeOld map[string]bool // guilds whose old channels must be looked at
}

type pbBundleRefresher interface {
	GlobalRebuildGroupBundles(ctx context.Context, guildID string) error
	RefreshAllGroupBundles(ctx context.Context, guildID string) error
}

// pollChannels tells which channels have a poll.
type pollChannels interface {
	// OpenPollChannels returns those with a poll that takes votes now.
	OpenPollChannels(ctx context.Context, guildID string) ([]string, error)
	// UnusedPollChannels returns those with a poll whose result is not used yet.
	UnusedPollChannels(ctx context.Context, guildID string) ([]string, error)
}

func newGuildInitializer(api api, store guildInitializerStore, eventBoard *eventBoard, pbService pbBundleRefresher, votes pollChannels, problems *problemLog) *guildInitializer {
	return &guildInitializer{
		api:        api,
		store:      store,
		eventBoard: eventBoard,
		pbService:  pbService,
		votes:      votes,
		problems:   problems,
		locks:      newGuildLocks(),
		removeOld:  make(map[string]bool),
	}
}

// InitializeGuild makes everything the bot needs in the guild at its start.
// Each channel and message is saved as soon as it exists, so a run that fails
// halfway can be repeated without making anything twice.
func (gi *guildInitializer) InitializeGuild(ctx context.Context, guildID string) error {
	if err := gi.store.CreateGuild(ctx, guildID); err != nil {
		return fmt.Errorf("create guild entry: %w", err)
	}
	eventsErr := gi.Publish(ctx, guildID, true)
	pbErr := gi.keepPBBoards(ctx, guildID)
	return errors.Join(eventsErr, pbErr)
}

// IsIn reports whether the bot is in a guild, as far as the gateway told it.
func (gi *guildInitializer) IsIn(guildID string) bool {
	_, err := gi.api.session.State.Guild(guildID)
	return err == nil
}

// Publish makes the channels that are missing and brings the weekly post up to
// date. It opens the channel for the vote while members can vote, and hides it
// otherwise. After a start of the bot and after a week change it also removes the
// old channels, once everything new is there. Admins hear about problems.
func (gi *guildInitializer) Publish(ctx context.Context, guildID string, startOrWeekChange bool) error {
	unlock, err := gi.locks.lock(ctx, guildID)
	if err != nil {
		return err
	}
	defer unlock()
	if startOrWeekChange {
		gi.setRemoveOld(guildID, true)
	}

	guild, err := gi.store.Guild(ctx, guildID)
	if err != nil {
		return fmt.Errorf("load guild entry: %w", err)
	}
	before := []string{guild.EventsChannelID, guild.VoteChannelID, guild.PBProofsChannelID, guild.PBLeaderboardChannelID}
	channels, channelsErr := gi.keepChannels(ctx, guild)
	if channelsErr != nil {
		gi.problems.Report(ctx, guildID, problemSetup, fmt.Sprintf("⚠️ The channels of the bot could not be set up: %v. The bot tries again later.", channelsErr))
	} else {
		gi.problems.Solve(ctx, guildID, problemSetup, "✅ The channels of the bot are set up now.")
	}
	voteErr := gi.keepVoteChannel(ctx, guild, channels)
	posted, postErr := gi.eventBoard.Refresh(ctx, guildID)
	if !startOrWeekChange {
		channels = slices.DeleteFunc(channels, func(c *discordgo.Channel) bool { return slices.Contains(before, c.ID) })
	}
	gi.keepOutThreads(ctx, guildID, channels)
	if err := errors.Join(channelsErr, voteErr, postErr); err != nil {
		return err
	}
	if !posted || !gi.mustRemoveOld(guildID) {
		return nil
	}
	if err := gi.removeOldChannels(ctx, guild); err != nil {
		return fmt.Errorf("remove old channels: %w", err)
	}
	gi.setRemoveOld(guildID, false)
	return nil
}

func (gi *guildInitializer) setRemoveOld(guildID string, remove bool) {
	gi.mu.Lock()
	defer gi.mu.Unlock()
	gi.removeOld[guildID] = remove
}

func (gi *guildInitializer) mustRemoveOld(guildID string) bool {
	gi.mu.Lock()
	defer gi.mu.Unlock()
	return gi.removeOld[guildID]
}

// saveGuild also saves when ctx has timed out: what was made on Discord
// exists and must not be forgotten.
func (gi *guildInitializer) saveGuild(ctx context.Context, guild *database.Guild) error {
	if err := gi.store.SaveGuild(context.WithoutCancel(ctx), guild); err != nil {
		return fmt.Errorf("save guild: %w", err)
	}
	return nil
}

// keepChannels makes sure that the category of the bot has its channels.
// Existing PB channels move into it. A channel is only made again if Discord
// says that it does not exist. It returns the channels that are there, also with
// an error, but without the one that the admins chose for their messages.
func (gi *guildInitializer) keepChannels(ctx context.Context, guild *database.Guild) (channels []*discordgo.Channel, err error) {
	existing, err := gi.api.guildChannels(ctx, guild.GuildID)
	if err != nil {
		return nil, fmt.Errorf("list the channels: %w", err)
	}
	category, err := gi.findChannel(ctx, existing, guild.EventsCategoryID)
	if err != nil {
		return nil, fmt.Errorf("look up the category %s: %w", categoryName, err)
	}
	if category == nil {
		category, err = gi.createChannel(ctx, guild, existing, &guild.EventsCategoryID, newChannel{
			Name:     categoryName,
			Type:     discordgo.ChannelTypeGuildCategory,
			Position: placeOf(existing, guild.BOTWCategoryID),
		})
		if err != nil {
			return nil, err
		}
	} else {
		gi.keepName(ctx, guild.GuildID, category, categoryName)
	}

	var errs []error
	for _, wanted := range []struct {
		name string
		id   *string
	}{
		{eventsName, &guild.EventsChannelID},
		{voteName, &guild.VoteChannelID},
		{proofsName, &guild.PBProofsChannelID},
		{pbLeaderboardName, &guild.PBLeaderboardChannelID},
	} {
		channel, err := gi.keepChannel(ctx, guild, existing, category.ID, wanted.name, wanted.id)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if channel.ID != guild.LogChannelID {
			channels = append(channels, channel)
		}
	}
	if len(errs) > 0 {
		return channels, errors.Join(errs...)
	}
	return channels, gi.orderChannels(ctx, guild.GuildID, channels)
}

// findChannel returns the channel with a saved ID, or nil if it does not exist.
func (gi *guildInitializer) findChannel(ctx context.Context, existing []*discordgo.Channel, id string) (*discordgo.Channel, error) {
	if id == "" {
		return nil, nil
	}
	if i := slices.IndexFunc(existing, func(c *discordgo.Channel) bool { return c.ID == id }); i >= 0 {
		return existing[i], nil
	}
	channel, err := gi.api.channel(ctx, id)
	if isGoneErr(err) {
		return nil, nil
	}
	return channel, err
}

func (gi *guildInitializer) keepChannel(ctx context.Context, guild *database.Guild, existing []*discordgo.Channel, categoryID, name string, id *string) (*discordgo.Channel, error) {
	channel, err := gi.findChannel(ctx, existing, *id)
	if err != nil {
		return nil, fmt.Errorf("look up #%s: %w", name, err)
	}
	if channel == nil {
		overwrites, err := gi.readOnlyPermissions(ctx, guild.GuildID)
		if err != nil {
			return nil, fmt.Errorf("load the roles for #%s: %w", name, err)
		}
		return gi.createChannel(ctx, guild, existing, id, newChannel{
			Name:                 name,
			Type:                 discordgo.ChannelTypeGuildText,
			ParentID:             categoryID,
			PermissionOverwrites: overwrites,
		})
	}
	if channel.ID == guild.LogChannelID {
		return channel, nil // the admins chose where it is and how it is called
	}
	oldName := channel.Name
	if channel.ParentID != categoryID {
		channel, err = gi.api.moveChannel(ctx, channel.ID, categoryID)
		if err != nil {
			return nil, fmt.Errorf("move #%s into %s: %w", oldName, categoryName, err)
		}
		log.Printf("[Guild %s] Moved #%s into %s", guild.GuildID, oldName, categoryName)
	}
	gi.keepName(ctx, guild.GuildID, channel, name)
	return channel, nil
}

// keepName renames a channel or a category that still has a name of an earlier
// version. Discord allows 2 renames in 10 minutes, and nothing needs the new name.
func (gi *guildInitializer) keepName(ctx context.Context, guildID string, channel *discordgo.Channel, name string) {
	if !slices.Contains(oldChannelNames[name], channel.Name) {
		return
	}
	if err := gi.api.renameChannel(ctx, channel.ID, name); err != nil {
		log.Printf("[Guild %s] Could not rename %s to %s yet: %v", guildID, channel.Name, name, err)
	}
}

// placeOf returns the position of a channel, or nil if it is not there.
func placeOf(channels []*discordgo.Channel, id string) *int {
	for _, channel := range channels {
		if id != "" && channel.ID == id {
			return &channel.Position
		}
	}
	return nil
}

// createChannel makes a channel and saves its ID, unless an earlier attempt made
// it without the bot knowing.
func (gi *guildInitializer) createChannel(ctx context.Context, guild *database.Guild, existing []*discordgo.Channel, id *string, data newChannel) (*discordgo.Channel, error) {
	channel, err := gi.findUnsavedChannel(ctx, guild, existing, data)
	if err != nil {
		return nil, fmt.Errorf("look for an earlier %s: %w", data.Name, err)
	}
	if channel != nil {
		log.Printf("[Guild %s] Found %s from an earlier attempt: %s", guild.GuildID, data.Name, channel.ID)
	} else {
		channel, err = gi.api.createChannel(ctx, guild.GuildID, data)
		if err != nil {
			return nil, fmt.Errorf("create %s: %w", data.Name, err)
		}
		log.Printf("[Guild %s] Created %s: %s", guild.GuildID, data.Name, channel.ID)
	}
	*id = channel.ID
	return channel, gi.saveGuild(ctx, guild)
}

// findUnsavedChannel looks for a channel as described by data, or returns nil. It
// exists if the bot never got the answer to an earlier attempt. A category must
// be empty, because the bot saves its category before it puts anything in it.
func (gi *guildInitializer) findUnsavedChannel(ctx context.Context, guild *database.Guild, existing []*discordgo.Channel, data newChannel) (*discordgo.Channel, error) {
	for _, channel := range existing {
		if channel.Name != data.Name || channel.Type != data.Type || channel.ParentID != data.ParentID || channel.ID == guild.LogChannelID {
			continue
		}
		if channel.Type == discordgo.ChannelTypeGuildCategory {
			empty, err := gi.isEmptyCategory(ctx, guild.GuildID, existing, channel.ID)
			if err != nil {
				return nil, err
			}
			if !empty {
				continue
			}
		}
		return channel, nil
	}
	return nil, nil
}

// orderChannels puts the channels in the given order if they are not.
func (gi *guildInitializer) orderChannels(ctx context.Context, guildID string, channels []*discordgo.Channel) error {
	// Discord orders channels at the same position by their ID.
	inOrder := slices.IsSortedFunc(channels, func(a, b *discordgo.Channel) int {
		return cmp.Or(cmp.Compare(a.Position, b.Position), cmp.Compare(len(a.ID), len(b.ID)), cmp.Compare(a.ID, b.ID))
	})
	if inOrder {
		return nil
	}
	first := slices.MinFunc(channels, func(a, b *discordgo.Channel) int { return cmp.Compare(a.Position, b.Position) }).Position
	positions := make([]channelPosition, len(channels))
	for i, channel := range channels {
		positions[i] = channelPosition{ID: channel.ID, Position: first + i}
	}
	if err := gi.api.orderChannels(ctx, guildID, positions); err != nil {
		return fmt.Errorf("order the channels: %w", err)
	}
	return nil
}

// readOnlyPermissions creates permission overwrites so @everyone can view but
// not send, while the bot, server owner, and "admin" role can send.
func (gi *guildInitializer) readOnlyPermissions(ctx context.Context, guildID string) ([]*discordgo.PermissionOverwrite, error) {
	guild, err := gi.api.guild(ctx, guildID)
	if err != nil {
		return nil, err
	}
	allowSend := int64(discordgo.PermissionViewChannel | discordgo.PermissionSendMessages)
	overwrites := []*discordgo.PermissionOverwrite{
		{ID: guildID, Type: discordgo.PermissionOverwriteTypeRole, Allow: discordgo.PermissionViewChannel, Deny: discordgo.PermissionSendMessages},
	}
	if user := gi.api.session.State.User; user != nil {
		overwrites = append(overwrites, &discordgo.PermissionOverwrite{
			ID: user.ID, Type: discordgo.PermissionOverwriteTypeMember, Allow: allowSend,
		})
	}
	if guild.OwnerID != "" {
		overwrites = append(overwrites, &discordgo.PermissionOverwrite{
			ID: guild.OwnerID, Type: discordgo.PermissionOverwriteTypeMember, Allow: allowSend,
		})
	}
	for _, r := range guild.Roles {
		if strings.EqualFold(r.Name, "admin") {
			overwrites = append(overwrites, &discordgo.PermissionOverwrite{
				ID: r.ID, Type: discordgo.PermissionOverwriteTypeRole, Allow: allowSend,
			})
			break
		}
	}
	return overwrites, nil
}

// keepPBBoards makes sure that the messages of the PB boards exist and are up
// to date. Admins hear about problems.
func (gi *guildInitializer) keepPBBoards(ctx context.Context, guildID string) error {
	guild, err := gi.store.Guild(ctx, guildID)
	if err != nil {
		return fmt.Errorf("load guild entry: %w", err)
	}
	err = gi.ensurePBLeaderboardMessages(ctx, guild)
	gi.problems.reportPBBoards(ctx, guildID, err)
	return err
}

func (gi *guildInitializer) ensurePBLeaderboardMessages(ctx context.Context, guild *database.Guild) error {
	if guild.PBLeaderboardChannelID == "" {
		return nil
	}
	if gi.pbService == nil {
		return fmt.Errorf("pb service is required for grouped leaderboard initialization")
	}

	categories, err := gi.store.ActivePBCategories(ctx)
	if err != nil {
		return fmt.Errorf("load pb categories: %w", err)
	}
	if len(categories) == 0 {
		return nil
	}

	requiredGroups := map[string]struct{}{
		pb.SubmissionRulesGroupName: {},
	}
	for _, category := range categories {
		if category == nil {
			continue
		}
		requiredGroups[category.GroupName] = struct{}{}
	}

	states, err := gi.store.ListPBGroupBundleMessagesByGuild(ctx, guild.GuildID)
	if err != nil {
		return fmt.Errorf("load pb group bundle states: %w", err)
	}

	stateByGroup := make(map[string]*database.PBLeaderboardMessage, len(states))
	for _, state := range states {
		if state == nil {
			continue
		}
		stateByGroup[state.GroupName] = state
	}
	quickLinks := stateByGroup[pb.QuickLinksStateGroupName]

	// Quick Links is posted last, so without it an earlier run stopped halfway.
	// RefreshAllGroupBundles posts the rest.
	interrupted := len(states) > 0 && quickLinks == nil
	needsGlobalRebuild := len(states) == 0
	if !needsGlobalRebuild && !interrupted {
		for groupName := range requiredGroups {
			state := stateByGroup[groupName]
			if state == nil {
				needsGlobalRebuild = true
				break
			}
			_, err := gi.api.message(ctx, state.ChannelID, state.MessageID)
			if isGoneErr(err) {
				needsGlobalRebuild = true
				break
			}
			if err != nil {
				return fmt.Errorf("look up the %s board: %w", groupTitle(groupName), err)
			}
		}
		if !needsGlobalRebuild {
			_, err := gi.api.message(ctx, quickLinks.ChannelID, quickLinks.MessageID)
			if err != nil && !isGoneErr(err) {
				return fmt.Errorf("look up the quick links: %w", err)
			}
			needsGlobalRebuild = err != nil
		}
	}

	if needsGlobalRebuild {
		if err := gi.pbService.GlobalRebuildGroupBundles(ctx, guild.GuildID); err != nil {
			return fmt.Errorf("failed pb global rebuild: %w", err)
		}
		return nil
	}

	if err := gi.pbService.RefreshAllGroupBundles(ctx, guild.GuildID); err != nil {
		return fmt.Errorf("refresh pb group bundles: %w", err)
	}
	return nil
}

// guildInitializerStore is the minimal persistence interface for guild initialization.
type guildInitializerStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	CreateGuild(ctx context.Context, guildID string) error
	SaveGuild(ctx context.Context, guild *database.Guild) error
	SetVoteOpen(ctx context.Context, guildID string, open bool) error
	ActivePBCategories(ctx context.Context) ([]*database.PBCategory, error)
	ListPBGroupBundleMessagesByGuild(ctx context.Context, guildID string) ([]*database.PBLeaderboardMessage, error)
}
