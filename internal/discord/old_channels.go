package discord

import (
	"context"
	"fmt"
	"log"
	"slices"

	"osrs-events/internal/database"

	"github.com/bwmarrin/discordgo"
)

// removeOldChannels deletes the BOTW and SOTW channels from before the Clan
// Events category, and then their categories and the old PB category if those
// are empty. It only knows them by the IDs that the bot saved. An error means
// that it must be tried again soon; a deletion that Discord refuses goes to the
// admins instead.
func (gi *guildInitializer) removeOldChannels(ctx context.Context, guild *database.Guild) error {
	channelIDs := []*string{&guild.BOTWChannelID, &guild.BOTWOverallChannelID, &guild.SOTWChannelID, &guild.SOTWOverallChannelID}
	categoryIDs := []*string{&guild.BOTWCategoryID, &guild.SOTWCategoryID, &guild.PBCategoryID}
	if !slices.ContainsFunc(slices.Concat(channelIDs, categoryIDs), func(id *string) bool { return *id != "" }) {
		return nil
	}
	votedIn, err := gi.votes.UnusedPollChannels(ctx, guild.GuildID)
	if err != nil {
		return fmt.Errorf("look for unused polls: %w", err)
	}
	channels, err := gi.api.guildChannels(ctx, guild.GuildID)
	if err != nil {
		return fmt.Errorf("list channels: %w", err)
	}
	for _, id := range channelIDs {
		if *id == "" || slices.Contains(votedIn, *id) {
			continue
		}
		latest, err := gi.store.Guild(ctx, guild.GuildID)
		if err != nil {
			return fmt.Errorf("load guild: %w", err)
		}
		inUse := []string{latest.LogChannelID, guild.EventsChannelID, guild.PBProofsChannelID, guild.PBLeaderboardChannelID}
		if slices.Contains(inUse, *id) {
			if err := gi.forget(ctx, guild, id); err != nil {
				return err
			}
			continue
		}
		if err := gi.deleteOldChannel(ctx, guild, channels, id); err != nil {
			return err
		}
	}

	channels, err = gi.api.guildChannels(ctx, guild.GuildID)
	if err != nil {
		return fmt.Errorf("list channels: %w", err)
	}
	for _, id := range categoryIDs {
		if *id == "" || slices.ContainsFunc(channels, func(c *discordgo.Channel) bool { return c.ParentID == *id }) {
			continue
		}
		if err := gi.deleteOldChannel(ctx, guild, channels, id); err != nil {
			return err
		}
	}
	return nil
}

func (gi *guildInitializer) deleteOldChannel(ctx context.Context, guild *database.Guild, existing []*discordgo.Channel, id *string) error {
	problem := problemOldChannel + *id
	channel, err := gi.findChannel(ctx, existing, *id)
	switch {
	case err != nil && !isRefused(err):
		return fmt.Errorf("look up old channel %s: %w", *id, err)
	case err != nil:
		channel = &discordgo.Channel{Name: *id}
	case channel == nil:
		gi.problems.Solve(ctx, guild.GuildID, problem, "✅ An old channel that the bot could not delete is gone.")
		return gi.forget(ctx, guild, id)
	case channel.GuildID != "" && channel.GuildID != guild.GuildID:
		log.Printf("[Guild %s] Old channel %s is in another server (%s), not deleting it", guild.GuildID, *id, channel.GuildID)
		return gi.forget(ctx, guild, id)
	default:
		err = gi.api.deleteChannel(ctx, *id)
	}
	if isGoneErr(err) {
		err = nil
	}
	if err != nil && !isRefused(err) {
		return fmt.Errorf("delete old channel %s: %w", channel.Name, err)
	}
	if err != nil {
		gi.problems.Report(ctx, guild.GuildID, problem, fmt.Sprintf("⚠️ The bot may not delete the old channel **%s**: %v. Delete it by hand, or give the bot access to it and Manage Channels. The bot tries again at its next start.", channel.Name, err))
		return nil
	}
	log.Printf("[Guild %s] Deleted old channel %s (%s)", guild.GuildID, channel.Name, *id)
	gi.problems.Solve(ctx, guild.GuildID, problem, fmt.Sprintf("✅ The old channel **%s** is deleted now.", channel.Name))
	return gi.forget(ctx, guild, id)
}

func (gi *guildInitializer) forget(ctx context.Context, guild *database.Guild, id *string) error {
	*id = ""
	return gi.saveGuild(ctx, guild)
}
