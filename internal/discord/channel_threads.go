package discord

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/bwmarrin/discordgo"
)

const (
	threadRights = discordgo.PermissionCreatePublicThreads | discordgo.PermissionCreatePrivateThreads | discordgo.PermissionSendMessagesInThreads
	// threadsTimeout is for all channels together, so that the rest of the setup
	// has time left.
	threadsTimeout = 10 * time.Second
)

// keepOutThreads denies @everyone the rights for threads that are not set in the
// channels. Discord refuses that if the bot does not have those rights itself,
// and nothing depends on it.
func (gi *guildInitializer) keepOutThreads(ctx context.Context, guildID string, channels []*discordgo.Channel) {
	ctx, cancel := context.WithTimeout(ctx, threadsTimeout)
	defer cancel()
	var errs []error
	for _, channel := range channels {
		rights, changed := withoutThreads(everyoneRights(guildID, channel))
		if !changed {
			continue
		}
		if err := gi.setEveryoneRights(ctx, channel, rights); err != nil {
			errs = append(errs, fmt.Errorf("#%s: %w", channel.Name, err))
		}
	}
	if len(errs) > 0 {
		log.Printf("[Guild %s] Members can start threads: %q", guildID, errors.Join(errs...).Error())
	}
}

// everyoneRights returns what is set for @everyone, a role with the ID of the server.
func everyoneRights(guildID string, channel *discordgo.Channel) discordgo.PermissionOverwrite {
	for _, rights := range channel.PermissionOverwrites {
		if rights.ID == guildID {
			return *rights
		}
	}
	return discordgo.PermissionOverwrite{ID: guildID, Type: discordgo.PermissionOverwriteTypeRole}
}

// setEveryoneRights replaces everything that is set for @everyone, also in
// channel, so that the next change starts from it.
func (gi *guildInitializer) setEveryoneRights(ctx context.Context, channel *discordgo.Channel, rights discordgo.PermissionOverwrite) error {
	if err := gi.api.setPermissions(ctx, channel.ID, rights); err != nil {
		return err
	}
	channel.PermissionOverwrites = append(slices.DeleteFunc(channel.PermissionOverwrites,
		func(o *discordgo.PermissionOverwrite) bool { return o.ID == rights.ID }), &rights)
	return nil
}

func withoutThreads(rights discordgo.PermissionOverwrite) (denied discordgo.PermissionOverwrite, changed bool) {
	open := threadRights &^ (rights.Allow | rights.Deny)
	rights.Deny |= open
	return rights, open != 0
}
