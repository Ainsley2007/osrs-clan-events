package discord

import (
	"context"
	"fmt"
	"log"
	"strings"

	"osrs-events/internal/database"
	"osrs-events/internal/pb"

	"github.com/bwmarrin/discordgo"
)

// guildInitializer creates the categories, channels and messages the bot
// needs in a guild.
type guildInitializer struct {
	session            *discordgo.Session
	store              guildInitializerStore
	leaderboardService *eventBoard
	pbService          pbBundleRefresher
}

type pbBundleRefresher interface {
	GlobalRebuildGroupBundles(ctx context.Context, guildID string) error
	RefreshAllGroupBundles(ctx context.Context, guildID string) error
}

// newGuildInitializer returns an guildInitializer.
func newGuildInitializer(session *discordgo.Session, store guildInitializerStore, leaderboardService *eventBoard, pbService pbBundleRefresher) *guildInitializer {
	return &guildInitializer{
		session:            session,
		store:              store,
		leaderboardService: leaderboardService,
		pbService:          pbService,
	}
}

// InitializeGuild creates any missing categories, channels and messages for
// the guild. It is safe to run again.
func (gi *guildInitializer) InitializeGuild(ctx context.Context, guildID string) error {
	guild, err := gi.store.Guild(ctx, guildID)
	newGuild := false
	if err != nil {
		guild = &database.Guild{
			GuildID:      guildID,
			IntervalDay:  "Sunday",
			IntervalTime: "22:00",
		}
		log.Printf("[Guild %s] Creating new guild entry", guildID)
		if err := gi.store.SaveGuild(ctx, guild); err != nil {
			return fmt.Errorf("create guild entry: %w", err)
		}
		newGuild = true
	}

	modCategories, err := gi.ensureCategories(ctx, guild)
	if err != nil {
		return fmt.Errorf("ensure categories: %w", err)
	}
	modChannels, err := gi.ensureChannels(ctx, guild)
	if err != nil {
		return fmt.Errorf("ensure channels: %w", err)
	}
	modMessages, err := gi.ensureMessages(ctx, guild)
	if err != nil {
		return fmt.Errorf("ensure messages: %w", err)
	}
	modPBMessages, err := gi.ensurePBLeaderboardMessages(ctx, guild)
	if err != nil {
		return fmt.Errorf("ensure pb messages: %w", err)
	}

	// Only persist guild when we created something (new guild or recreated category/channel/message)
	if newGuild || modCategories || modChannels || modMessages || modPBMessages {
		if err := gi.store.SaveGuild(ctx, guild); err != nil {
			return fmt.Errorf("save guild: %w", err)
		}
	}

	gi.refreshLeaderboards(ctx, guildID)

	return nil
}

// categoryDisplayName returns the display name for a BOTW/SOTW category.
// When metricName is empty, returns base name (e.g. "╔═══BOTW═══╗").
// When metricName is set, returns event-specific name (e.g. "╔═══BOTW - Vorkath═══╗").
func categoryDisplayName(eventType database.EventType, metricName string) string {
	upper := strings.ToUpper(string(eventType))
	if metricName == "" {
		return fmt.Sprintf("╔═══%s═══╗", upper)
	}
	return fmt.Sprintf("╔═══%s - %s═══╗", upper, metricName)
}

func (gi *guildInitializer) ensureCategories(ctx context.Context, guild *database.Guild) (modified bool, err error) {
	botwMetric := ""
	if e, eerr := gi.store.ActiveEvent(ctx, guild.GuildID, database.EventTypeBOTW); eerr == nil && e != nil {
		botwMetric = e.MetricJSONID
	}
	mod, err := gi.ensureCategory(ctx, guild.GuildID, database.EventTypeBOTW, botwMetric, &guild.BOTWCategoryID)
	if err != nil {
		return false, err
	}
	modified = modified || mod

	sotwMetric := ""
	if e, eerr := gi.store.ActiveEvent(ctx, guild.GuildID, database.EventTypeSOTW); eerr == nil && e != nil {
		sotwMetric = e.MetricJSONID
	}
	mod, err = gi.ensureCategory(ctx, guild.GuildID, database.EventTypeSOTW, sotwMetric, &guild.SOTWCategoryID)
	if err != nil {
		return false, err
	}
	modified = modified || mod

	mod, err = gi.ensureNamedCategory(guild.GuildID, "pb Leaderboards", &guild.PBCategoryID)
	if err != nil {
		return false, err
	}
	modified = modified || mod

	return modified, nil
}

func (gi *guildInitializer) ensureCategory(_ context.Context, guildID string, eventType database.EventType, metricName string, categoryID *string) (modified bool, err error) {
	name := categoryDisplayName(eventType, metricName)
	if *categoryID != "" {
		channel, err := gi.session.Channel(*categoryID)
		if err == nil && channel != nil {
			return false, nil
		}
		log.Printf("[Guild %s] Category %s (ID: %s) not found in Discord, recreating", guildID, name, *categoryID)
	}

	channel, err := gi.session.GuildChannelCreateComplex(guildID, discordgo.GuildChannelCreateData{
		Name: name,
		Type: discordgo.ChannelTypeGuildCategory,
	})
	if err != nil {
		return false, fmt.Errorf("create category %s: %w", name, err)
	}

	*categoryID = channel.ID
	log.Printf("[Guild %s] Created category %s: %s", guildID, name, channel.ID)
	return true, nil
}

// RenameCategory renames a Discord category channel
func (gi *guildInitializer) RenameCategory(ctx context.Context, guildID, categoryID, newName string) error {
	if categoryID == "" {
		return fmt.Errorf("category ID is empty")
	}

	_, err := gi.session.ChannelEdit(categoryID, &discordgo.ChannelEdit{
		Name: newName,
	})
	if err != nil {
		return fmt.Errorf("rename category %s to %s: %w", categoryID, newName, err)
	}

	log.Printf("[Guild %s] Renamed category %s to %s", guildID, categoryID, newName)
	return nil
}

// RenameCategoryForEvent renames the category based on the event type and metric name
func (gi *guildInitializer) RenameCategoryForEvent(ctx context.Context, guild *database.Guild, eventType database.EventType, event *database.Event) error {
	var categoryID string
	if eventType == database.EventTypeBOTW {
		categoryID = guild.BOTWCategoryID
	} else {
		categoryID = guild.SOTWCategoryID
	}
	if categoryID == "" {
		return nil
	}
	// Use MetricJSONID (boss/skill name), not tracked bosses
	newName := categoryDisplayName(eventType, event.MetricJSONID)
	return gi.RenameCategory(ctx, guild.GuildID, categoryID, newName)
}

func (gi *guildInitializer) ensureChannels(ctx context.Context, guild *database.Guild) (modified bool, err error) {
	mod, err := gi.ensureChannel(ctx, guild.GuildID, "botw-weekly", guild.BOTWCategoryID, &guild.BOTWChannelID)
	if err != nil {
		return false, err
	}
	modified = modified || mod
	mod, err = gi.ensureChannel(ctx, guild.GuildID, "botw-overall", guild.BOTWCategoryID, &guild.BOTWOverallChannelID)
	if err != nil {
		return false, err
	}
	modified = modified || mod
	mod, err = gi.ensureChannel(ctx, guild.GuildID, "sotw-weekly", guild.SOTWCategoryID, &guild.SOTWChannelID)
	if err != nil {
		return false, err
	}
	modified = modified || mod
	mod, err = gi.ensureChannel(ctx, guild.GuildID, "sotw-overall", guild.SOTWCategoryID, &guild.SOTWOverallChannelID)
	if err != nil {
		return false, err
	}
	modified = modified || mod
	mod, err = gi.ensureChannel(ctx, guild.GuildID, "pb-leaderboard", guild.PBCategoryID, &guild.PBLeaderboardChannelID)
	if err != nil {
		return false, err
	}
	modified = modified || mod
	mod, err = gi.ensureChannel(ctx, guild.GuildID, "pb-proofs", guild.PBCategoryID, &guild.PBProofsChannelID)
	if err != nil {
		return false, err
	}
	modified = modified || mod
	return modified, nil
}

func (gi *guildInitializer) ensureNamedCategory(guildID, name string, categoryID *string) (modified bool, err error) {
	if *categoryID != "" {
		channel, err := gi.session.Channel(*categoryID)
		if err == nil && channel != nil {
			return false, nil
		}
		log.Printf("[Guild %s] Category %s (ID: %s) not found in Discord, recreating", guildID, name, *categoryID)
	}

	channel, err := gi.session.GuildChannelCreateComplex(guildID, discordgo.GuildChannelCreateData{
		Name: name,
		Type: discordgo.ChannelTypeGuildCategory,
	})
	if err != nil {
		return false, fmt.Errorf("create category %s: %w", name, err)
	}

	*categoryID = channel.ID
	log.Printf("[Guild %s] Created category %s: %s", guildID, name, channel.ID)
	return true, nil
}

func (gi *guildInitializer) ensureChannel(_ context.Context, guildID, name, parentID string, channelID *string) (modified bool, err error) {
	if *channelID != "" {
		channel, err := gi.session.Channel(*channelID)
		if err == nil && channel != nil {
			return false, nil
		}
		log.Printf("[Guild %s] Channel %s (ID: %s) not found in Discord, recreating", guildID, name, *channelID)
	}

	overwrites := gi.buildReadOnlyPermissions(guildID)

	channel, err := gi.session.GuildChannelCreateComplex(guildID, discordgo.GuildChannelCreateData{
		Name:                 name,
		Type:                 discordgo.ChannelTypeGuildText,
		ParentID:             parentID,
		PermissionOverwrites: overwrites,
	})
	if err != nil {
		return false, fmt.Errorf("create channel %s: %w", name, err)
	}

	*channelID = channel.ID
	log.Printf("[Guild %s] Created channel %s: %s", guildID, name, channel.ID)
	return true, nil
}

// buildReadOnlyPermissions creates permission overwrites so @everyone can view but not send,
// while the bot, server owner, and "admin" role can send.
func (gi *guildInitializer) buildReadOnlyPermissions(guildID string) []*discordgo.PermissionOverwrite {
	allowSend := int64(discordgo.PermissionViewChannel | discordgo.PermissionSendMessages)
	overwrites := []*discordgo.PermissionOverwrite{
		{ID: guildID, Type: discordgo.PermissionOverwriteTypeRole, Allow: discordgo.PermissionViewChannel, Deny: discordgo.PermissionSendMessages},
	}
	if gi.session.State != nil && gi.session.State.User != nil {
		overwrites = append(overwrites, &discordgo.PermissionOverwrite{
			ID: gi.session.State.User.ID, Type: discordgo.PermissionOverwriteTypeMember, Allow: allowSend,
		})
	}
	guild, err := gi.session.Guild(guildID)
	if err == nil {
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
	}
	return overwrites
}

func (gi *guildInitializer) ensureMessages(ctx context.Context, guild *database.Guild) (modified bool, err error) {
	mod, err := gi.ensureMessage(ctx, guild.GuildID, "BOTW Weekly", database.EventTypeBOTW, "weekly", guild.BOTWChannelID, &guild.BOTWMsgID)
	if err != nil {
		return false, err
	}
	modified = modified || mod
	mod, err = gi.ensureMessage(ctx, guild.GuildID, "BOTW Overall", database.EventTypeBOTW, "overall", guild.BOTWOverallChannelID, &guild.BOTWOverallMsgID)
	if err != nil {
		return false, err
	}
	modified = modified || mod
	mod, err = gi.ensureMessage(ctx, guild.GuildID, "SOTW Weekly", database.EventTypeSOTW, "weekly", guild.SOTWChannelID, &guild.SOTWMsgID)
	if err != nil {
		return false, err
	}
	modified = modified || mod
	mod, err = gi.ensureMessage(ctx, guild.GuildID, "SOTW Overall", database.EventTypeSOTW, "overall", guild.SOTWOverallChannelID, &guild.SOTWOverallMsgID)
	if err != nil {
		return false, err
	}
	modified = modified || mod
	return modified, nil
}

func (gi *guildInitializer) ensureMessage(ctx context.Context, guildID, dashboardType string, eventType database.EventType, leaderboardType string, channelID string, messageID *string) (modified bool, err error) {
	if *messageID != "" {
		msg, err := gi.session.ChannelMessage(channelID, *messageID)
		if err == nil && msg != nil {
			return false, nil
		}
		log.Printf("[Guild %s] Message for %s (ID: %s) not found in Discord, recreating", guildID, dashboardType, *messageID)
		*messageID = "" // Clear invalid message ID
	}

	embed := &discordgo.MessageEmbed{
		Title:       fmt.Sprintf("%s Dashboard", dashboardType),
		Description: "Dashboard will be updated when competition starts.",
		Color:       0x5865F2,
	}

	msg, err := gi.session.ChannelMessageSendEmbed(channelID, embed)
	if err != nil {
		return false, fmt.Errorf("create message for %s: %w", dashboardType, err)
	}

	*messageID = msg.ID
	log.Printf("[Guild %s] Created message for %s: %s", guildID, dashboardType, msg.ID)

	if leaderboardType == "weekly" {
		if err := gi.leaderboardService.UpdateWeeklyLeaderboard(ctx, guildID, eventType); err == nil {
			log.Printf("[Guild %s] Updated %s leaderboard with active event data", guildID, dashboardType)
		}
	} else {
		// Overall leaderboard - always try to update (doesn't require active event)
		if err := gi.leaderboardService.UpdateOverallLeaderboard(ctx, guildID, eventType); err == nil {
			log.Printf("[Guild %s] Updated %s leaderboard", guildID, dashboardType)
		}
	}

	return true, nil
}

func (gi *guildInitializer) refreshLeaderboards(ctx context.Context, guildID string) {
	gi.leaderboardService.RefreshLeaderboards(ctx, guildID)
}

func (gi *guildInitializer) ensurePBLeaderboardMessages(ctx context.Context, guild *database.Guild) (bool, error) {
	if guild.PBLeaderboardChannelID == "" {
		return false, nil
	}
	if gi.pbService == nil {
		return false, fmt.Errorf("pb service is required for grouped leaderboard initialization")
	}

	categories, err := gi.store.ActivePBCategories(ctx)
	if err != nil {
		return false, fmt.Errorf("load pb categories: %w", err)
	}
	if len(categories) == 0 {
		return false, nil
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
		return false, fmt.Errorf("load pb group bundle states: %w", err)
	}

	needsGlobalRebuild := len(states) == 0
	if !needsGlobalRebuild {
		stateByGroup := make(map[string]*database.PBLeaderboardMessage, len(states))
		for _, state := range states {
			if state == nil {
				continue
			}
			stateByGroup[state.GroupName] = state
		}

		for groupName := range requiredGroups {
			state := stateByGroup[groupName]
			if state == nil {
				needsGlobalRebuild = true
				break
			}
			if _, msgErr := gi.session.ChannelMessage(state.ChannelID, state.MessageID); msgErr != nil {
				needsGlobalRebuild = true
				break
			}
		}
		if !needsGlobalRebuild {
			quickLinks := stateByGroup[pb.QuickLinksStateGroupName]
			if quickLinks == nil {
				needsGlobalRebuild = true
			} else if _, msgErr := gi.session.ChannelMessage(quickLinks.ChannelID, quickLinks.MessageID); msgErr != nil {
				needsGlobalRebuild = true
			}
		}
	}

	if needsGlobalRebuild {
		if err := gi.pbService.GlobalRebuildGroupBundles(ctx, guild.GuildID); err != nil {
			return false, fmt.Errorf("failed pb global rebuild: %w", err)
		}
		return true, nil
	}

	if err := gi.pbService.RefreshAllGroupBundles(ctx, guild.GuildID); err != nil {
		return false, fmt.Errorf("refresh pb group bundles: %w", err)
	}
	return false, nil
}

// guildInitializerStore is the minimal persistence interface for guild initialization.
type guildInitializerStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	SaveGuild(ctx context.Context, guild *database.Guild) error
	ActiveEvent(ctx context.Context, guildID string, eventType database.EventType) (*database.Event, error)
	ActivePBCategories(ctx context.Context) ([]*database.PBCategory, error)
	ListPBGroupBundleMessagesByGuild(ctx context.Context, guildID string) ([]*database.PBLeaderboardMessage, error)
}
