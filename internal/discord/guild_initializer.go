package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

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
// the guild. Each one is saved as soon as it exists, so a run that fails
// halfway can be repeated without making anything twice.
func (gi *guildInitializer) InitializeGuild(ctx context.Context, guildID string) error {
	guild, err := gi.store.Guild(ctx, guildID)
	if errors.Is(err, database.ErrNotFound) {
		guild = &database.Guild{
			GuildID:      guildID,
			IntervalDay:  "Sunday",
			IntervalTime: "22:00",
		}
		log.Printf("[Guild %s] Creating new guild entry", guildID)
		err = gi.saveGuild(ctx, guild)
	}
	if err != nil {
		return fmt.Errorf("load guild entry: %w", err)
	}

	if err := gi.ensureCategories(ctx, guild); err != nil {
		return fmt.Errorf("ensure categories: %w", err)
	}
	if err := gi.ensureChannels(ctx, guild); err != nil {
		return fmt.Errorf("ensure channels: %w", err)
	}
	if err := gi.ensureMessages(ctx, guild); err != nil {
		return fmt.Errorf("ensure messages: %w", err)
	}
	if err := gi.ensurePBLeaderboardMessages(ctx, guild); err != nil {
		return fmt.Errorf("ensure pb messages: %w", err)
	}

	gi.refreshLeaderboards(ctx, guildID)

	return nil
}

// saveGuild also saves when ctx has timed out: what was made on Discord
// exists and must not be forgotten.
func (gi *guildInitializer) saveGuild(ctx context.Context, guild *database.Guild) error {
	if err := gi.store.SaveGuild(context.WithoutCancel(ctx), guild); err != nil {
		return fmt.Errorf("save guild: %w", err)
	}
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

func (gi *guildInitializer) ensureCategories(ctx context.Context, guild *database.Guild) error {
	botwMetric := ""
	if e, eerr := gi.store.ActiveEvent(ctx, guild.GuildID, database.EventTypeBOTW); eerr == nil && e != nil {
		botwMetric = e.MetricJSONID
	}
	if err := gi.ensureCategory(ctx, guild, database.EventTypeBOTW, botwMetric, &guild.BOTWCategoryID); err != nil {
		return err
	}

	sotwMetric := ""
	if e, eerr := gi.store.ActiveEvent(ctx, guild.GuildID, database.EventTypeSOTW); eerr == nil && e != nil {
		sotwMetric = e.MetricJSONID
	}
	if err := gi.ensureCategory(ctx, guild, database.EventTypeSOTW, sotwMetric, &guild.SOTWCategoryID); err != nil {
		return err
	}

	if err := gi.ensureNamedCategory(ctx, guild, "pb Leaderboards", &guild.PBCategoryID); err != nil {
		return err
	}

	return nil
}

func (gi *guildInitializer) ensureCategory(ctx context.Context, guild *database.Guild, eventType database.EventType, metricName string, categoryID *string) error {
	name := categoryDisplayName(eventType, metricName)
	if *categoryID != "" {
		channel, err := gi.session.Channel(*categoryID)
		if err == nil && channel != nil {
			return nil
		}
		log.Printf("[Guild %s] Category %s (ID: %s) not found in Discord, recreating", guild.GuildID, name, *categoryID)
	}

	channel, err := gi.session.GuildChannelCreateComplex(guild.GuildID, discordgo.GuildChannelCreateData{
		Name: name,
		Type: discordgo.ChannelTypeGuildCategory,
	})
	if err != nil {
		return fmt.Errorf("create category %s: %w", name, err)
	}

	*categoryID = channel.ID
	log.Printf("[Guild %s] Created category %s: %s", guild.GuildID, name, channel.ID)
	return gi.saveGuild(ctx, guild)
}

const renameTimeout = 10 * time.Second

// RenameCategory renames a Discord category channel. Discord allows two renames
// in 10 minutes; a rename over that limit fails at once instead of waiting.
func (gi *guildInitializer) RenameCategory(ctx context.Context, guildID, categoryID, newName string) error {
	if categoryID == "" {
		return fmt.Errorf("category ID is empty")
	}
	if err := gi.renameChannelNow(ctx, categoryID, newName); err != nil {
		return fmt.Errorf("rename category %s to %s: %w", categoryID, newName, err)
	}

	log.Printf("[Guild %s] Renamed category %s to %s", guildID, categoryID, newName)
	return nil
}

// renameChannelNow does what Session.ChannelEdit does, except that ChannelEdit
// sleeps before the request while an earlier rename used up the limit. The
// separate bucket keeps that limit away from other requests for the channel.
func (gi *guildInitializer) renameChannelNow(ctx context.Context, channelID, newName string) error {
	ctx, cancel := context.WithTimeout(ctx, renameTimeout)
	defer cancel()
	body, err := json.Marshal(&discordgo.ChannelEdit{Name: newName})
	if err != nil {
		return err
	}

	endpoint := discordgo.EndpointChannel(channelID)
	limiter := gi.session.Ratelimiter
	bucket := limiter.GetBucket(endpoint + "#rename")
	bucket.Lock()
	if wait := limiter.GetWaitTime(bucket, 1); wait > 0 {
		bucket.Unlock()
		return fmt.Errorf("discord allows the next rename in %s", wait.Round(time.Second))
	}
	bucket.Remaining--
	_, err = gi.session.RequestWithLockedBucket(http.MethodPatch, endpoint, "application/json", body, bucket, 0, boundedRequestOptions(ctx)...)
	return err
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

func (gi *guildInitializer) ensureChannels(ctx context.Context, guild *database.Guild) error {
	if err := gi.ensureChannel(ctx, guild, "botw-weekly", guild.BOTWCategoryID, &guild.BOTWChannelID); err != nil {
		return err
	}
	if err := gi.ensureChannel(ctx, guild, "botw-overall", guild.BOTWCategoryID, &guild.BOTWOverallChannelID); err != nil {
		return err
	}
	if err := gi.ensureChannel(ctx, guild, "sotw-weekly", guild.SOTWCategoryID, &guild.SOTWChannelID); err != nil {
		return err
	}
	if err := gi.ensureChannel(ctx, guild, "sotw-overall", guild.SOTWCategoryID, &guild.SOTWOverallChannelID); err != nil {
		return err
	}
	if err := gi.ensureChannel(ctx, guild, "pb-leaderboard", guild.PBCategoryID, &guild.PBLeaderboardChannelID); err != nil {
		return err
	}
	if err := gi.ensureChannel(ctx, guild, "pb-proofs", guild.PBCategoryID, &guild.PBProofsChannelID); err != nil {
		return err
	}
	return nil
}

func (gi *guildInitializer) ensureNamedCategory(ctx context.Context, guild *database.Guild, name string, categoryID *string) error {
	if *categoryID != "" {
		channel, err := gi.session.Channel(*categoryID)
		if err == nil && channel != nil {
			return nil
		}
		log.Printf("[Guild %s] Category %s (ID: %s) not found in Discord, recreating", guild.GuildID, name, *categoryID)
	}

	channel, err := gi.session.GuildChannelCreateComplex(guild.GuildID, discordgo.GuildChannelCreateData{
		Name: name,
		Type: discordgo.ChannelTypeGuildCategory,
	})
	if err != nil {
		return fmt.Errorf("create category %s: %w", name, err)
	}

	*categoryID = channel.ID
	log.Printf("[Guild %s] Created category %s: %s", guild.GuildID, name, channel.ID)
	return gi.saveGuild(ctx, guild)
}

func (gi *guildInitializer) ensureChannel(ctx context.Context, guild *database.Guild, name, parentID string, channelID *string) error {
	if *channelID != "" {
		channel, err := gi.session.Channel(*channelID)
		if err == nil && channel != nil {
			return nil
		}
		log.Printf("[Guild %s] Channel %s (ID: %s) not found in Discord, recreating", guild.GuildID, name, *channelID)
	}

	overwrites := gi.buildReadOnlyPermissions(guild.GuildID)

	channel, err := gi.session.GuildChannelCreateComplex(guild.GuildID, discordgo.GuildChannelCreateData{
		Name:                 name,
		Type:                 discordgo.ChannelTypeGuildText,
		ParentID:             parentID,
		PermissionOverwrites: overwrites,
	})
	if err != nil {
		return fmt.Errorf("create channel %s: %w", name, err)
	}

	*channelID = channel.ID
	log.Printf("[Guild %s] Created channel %s: %s", guild.GuildID, name, channel.ID)
	return gi.saveGuild(ctx, guild)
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

func (gi *guildInitializer) ensureMessages(ctx context.Context, guild *database.Guild) error {
	if err := gi.ensureMessage(ctx, guild, "BOTW Weekly", database.EventTypeBOTW, "weekly", guild.BOTWChannelID, &guild.BOTWMsgID); err != nil {
		return err
	}
	if err := gi.ensureMessage(ctx, guild, "BOTW Overall", database.EventTypeBOTW, "overall", guild.BOTWOverallChannelID, &guild.BOTWOverallMsgID); err != nil {
		return err
	}
	if err := gi.ensureMessage(ctx, guild, "SOTW Weekly", database.EventTypeSOTW, "weekly", guild.SOTWChannelID, &guild.SOTWMsgID); err != nil {
		return err
	}
	if err := gi.ensureMessage(ctx, guild, "SOTW Overall", database.EventTypeSOTW, "overall", guild.SOTWOverallChannelID, &guild.SOTWOverallMsgID); err != nil {
		return err
	}
	return nil
}

func (gi *guildInitializer) ensureMessage(ctx context.Context, guild *database.Guild, dashboardType string, eventType database.EventType, leaderboardType string, channelID string, messageID *string) error {
	if *messageID != "" {
		msg, err := gi.session.ChannelMessage(channelID, *messageID)
		if err == nil && msg != nil {
			return nil
		}
		log.Printf("[Guild %s] Message for %s (ID: %s) not found in Discord, recreating", guild.GuildID, dashboardType, *messageID)
		*messageID = "" // Clear invalid message ID
	}

	embed := &discordgo.MessageEmbed{
		Title:       fmt.Sprintf("%s Dashboard", dashboardType),
		Description: "Dashboard will be updated when competition starts.",
		Color:       0x5865F2,
	}

	msg, err := gi.session.ChannelMessageSendEmbed(channelID, embed)
	if err != nil {
		return fmt.Errorf("create message for %s: %w", dashboardType, err)
	}

	*messageID = msg.ID
	log.Printf("[Guild %s] Created message for %s: %s", guild.GuildID, dashboardType, msg.ID)
	if err := gi.saveGuild(ctx, guild); err != nil {
		return err
	}

	if leaderboardType == "weekly" {
		if err := gi.leaderboardService.UpdateWeeklyLeaderboard(ctx, guild.GuildID, eventType); err == nil {
			log.Printf("[Guild %s] Updated %s leaderboard with active event data", guild.GuildID, dashboardType)
		}
	} else {
		// Overall messages don't require an active event
		update := gi.leaderboardService.updateSOTWOverall
		if eventType == database.EventTypeBOTW {
			update = gi.leaderboardService.UpdateQuarterLeaderboard
		}
		if err := update(ctx, guild.GuildID); err == nil {
			log.Printf("[Guild %s] Updated %s leaderboard", guild.GuildID, dashboardType)
		}
	}

	return nil
}

func (gi *guildInitializer) refreshLeaderboards(ctx context.Context, guildID string) {
	gi.leaderboardService.RefreshLeaderboards(ctx, guildID)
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
			if _, msgErr := gi.session.ChannelMessage(state.ChannelID, state.MessageID); msgErr != nil {
				needsGlobalRebuild = true
				break
			}
		}
		if !needsGlobalRebuild {
			if _, msgErr := gi.session.ChannelMessage(quickLinks.ChannelID, quickLinks.MessageID); msgErr != nil {
				needsGlobalRebuild = true
			}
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
	SaveGuild(ctx context.Context, guild *database.Guild) error
	ActiveEvent(ctx context.Context, guildID string, eventType database.EventType) (*database.Event, error)
	ActivePBCategories(ctx context.Context) ([]*database.PBCategory, error)
	ListPBGroupBundleMessagesByGuild(ctx context.Context, guildID string) ([]*database.PBLeaderboardMessage, error)
}
