package discord

import (
	"context"
	"errors"
	"fmt"
	"log"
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
		if err := gi.api.setPermissions(ctx, channel.ID, rights); err != nil {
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

func withoutThreads(rights discordgo.PermissionOverwrite) (denied discordgo.PermissionOverwrite, changed bool) {
	open := threadRights &^ (rights.Allow | rights.Deny)
	rights.Deny |= open
	return rights, open != 0
}
