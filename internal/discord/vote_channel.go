package discord

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"

	"osrs-events/internal/database"

	"github.com/bwmarrin/discordgo"
)

// keepVoteChannel opens the channel for the vote while it has a poll that takes
// votes, and hides it from the members otherwise. The channel is one of those in
// channels, unless it is not there or the admins chose it for their messages.
// An error means that it is worth trying again soon; a request that Discord
// refuses goes to the admins instead.
func (gi *guildInitializer) keepVoteChannel(ctx context.Context, guild *database.Guild, channels []*discordgo.Channel) error {
	pollsIn, err := gi.votes.OpenPollChannels(ctx, guild.GuildID)
	if err != nil {
		return fmt.Errorf("look for open polls: %w", err)
	}
	voting := guild.VoteChannelID != "" && slices.Contains(pollsIn, guild.VoteChannelID)
	// Without the channel nothing changed since the last time, unless the vote ended.
	open := voting && guild.VoteOpen && guild.VoteChannelID != guild.LogChannelID
	if i := slices.IndexFunc(channels, func(c *discordgo.Channel) bool { return c.ID == guild.VoteChannelID }); i >= 0 {
		err = gi.showVoteChannel(ctx, guild.GuildID, channels[i], voting)
		open = voting && everyoneRights(guild.GuildID, channels[i]).Allow&discordgo.PermissionViewChannel != 0
	}
	if open != guild.VoteOpen {
		saveErr := gi.store.SetVoteOpen(context.WithoutCancel(ctx), guild.GuildID, open)
		return errors.Join(err, saveErr)
	}
	return err
}

// showVoteChannel changes only whether @everyone can view the channel. It has a
// request of its own, because the bot may not have the right to change this.
func (gi *guildInitializer) showVoteChannel(ctx context.Context, guildID string, channel *discordgo.Channel, show bool) error {
	const view = discordgo.PermissionViewChannel
	rights := everyoneRights(guildID, channel)
	before := rights
	rights.Allow &^= view
	rights.Deny &^= view
	if show {
		rights.Allow |= view
	} else {
		rights.Deny |= view
	}
	if rights == before {
		return nil
	}
	if !show && !gi.canAlwaysView(channel) {
		log.Printf("[Guild %s] Not hiding #%s: the bot has no View Channel of its own there and could not see it any more", guildID, channel.Name)
		return nil
	}
	err := gi.setEveryoneRights(ctx, channel, rights)
	switch {
	case isForbidden(err):
		gi.problems.Report(ctx, guildID, problemVoteChannel, fmt.Sprintf("⚠️ The bot can't open or hide <#%s>: missing permissions. Give it **Manage Roles**. The bot keeps trying.", channel.ID))
		return nil
	case err != nil:
		return fmt.Errorf("open or hide #%s: %w", channel.Name, err)
	}
	gi.problems.Solve(ctx, guildID, problemVoteChannel, fmt.Sprintf("✅ The bot can open and hide <#%s> again.", channel.ID))
	return nil
}

// canAlwaysView reports whether the bot can view the channel, whatever is set
// for @everyone.
func (gi *guildInitializer) canAlwaysView(channel *discordgo.Channel) bool {
	bot := gi.api.session.State.User
	return bot != nil && slices.ContainsFunc(channel.PermissionOverwrites, func(o *discordgo.PermissionOverwrite) bool {
		return o.ID == bot.ID && o.Allow&discordgo.PermissionViewChannel != 0
	})
}
