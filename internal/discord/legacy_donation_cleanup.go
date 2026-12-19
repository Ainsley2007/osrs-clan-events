package discord

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"osrs-events/internal/database"

	"github.com/bwmarrin/discordgo"
)

// legacyDonationStore is the part of the store the one-time donation
// channel cleanup needs. The donations feature was removed; this migration
// deletes its leftover Discord channels and then its tables and columns.
type legacyDonationStore interface {
	LegacyDonationChannels(ctx context.Context) ([]database.LegacyDonationChannel, error)
	DropLegacyDonationData(ctx context.Context) error
}

// channelRemover looks up and deletes Discord channels. *discordgo.Session
// implements it.
type channelRemover interface {
	Channel(channelID string, options ...discordgo.RequestOption) (*discordgo.Channel, error)
	ChannelDelete(channelID string, options ...discordgo.RequestOption) (*discordgo.Channel, error)
}

// runLegacyDonationCleanup runs removeLegacyDonationChannels at most once per
// process. After a successful run the columns are gone, so later restarts
// find nothing to do.
func (b *Bot) runLegacyDonationCleanup(ready *discordgo.Ready) {
	b.legacyDonationCleanup.Do(func() {
		memberOf := make(map[string]bool, len(ready.Guilds))
		for _, g := range ready.Guilds {
			memberOf[g.ID] = true
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		removeLegacyDonationChannels(ctx, b.legacyStore, b.session, func(guildID string) bool { return memberOf[guildID] })
	})
}

// removeLegacyDonationChannels deletes every guild's stored donation channel
// in Discord, then drops the donation tables and columns. A failed deletion
// is logged with the IDs and channel name so an admin can remove the channel
// by hand; the data is dropped anyway. If the channels cannot be listed,
// nothing is dropped and the cleanup is retried on the next start.
func removeLegacyDonationChannels(ctx context.Context, store legacyDonationStore, dg channelRemover, inGuild func(guildID string) bool) {
	channels, err := store.LegacyDonationChannels(ctx)
	if err != nil {
		log.Printf("Donation channel cleanup: failed to list channels, will retry next start: %v", err)
		return
	}

	for _, c := range channels {
		if !inGuild(c.GuildID) {
			log.Printf("Donation channel cleanup: skipping guild %s channel %s (bot is no longer in the server)", c.GuildID, c.ChannelID)
			continue
		}
		deleteLegacyDonationChannel(ctx, dg, c)
	}

	if err := store.DropLegacyDonationData(ctx); err != nil {
		log.Printf("Donation channel cleanup: failed to drop donation tables and columns, will retry next start: %v", err)
		return
	}
	if len(channels) > 0 {
		log.Printf("Donation channel cleanup: complete (%d channel(s) processed)", len(channels))
	}
}

func deleteLegacyDonationChannel(ctx context.Context, dg channelRemover, c database.LegacyDonationChannel) {
	name := "unknown"
	ch, err := dg.Channel(c.ChannelID, discordgo.WithContext(ctx))
	switch {
	case isUnknownChannelErr(err):
		return // already deleted by hand
	case err != nil:
		log.Printf("Donation channel cleanup: could not look up channel %s in guild %s, trying to delete it anyway: %v", c.ChannelID, c.GuildID, err)
	default:
		name = ch.Name
		if ch.GuildID != "" && ch.GuildID != c.GuildID {
			log.Printf("Warning: donation channel cleanup: channel %s (#%s) belongs to guild %s, not %s; not deleting it", c.ChannelID, name, ch.GuildID, c.GuildID)
			return
		}
	}

	if _, err := dg.ChannelDelete(c.ChannelID, discordgo.WithContext(ctx)); err != nil {
		if isUnknownChannelErr(err) {
			return
		}
		log.Printf("Warning: donation channel cleanup: failed to delete channel %s (#%s) in guild %s; delete it by hand: %v", c.ChannelID, name, c.GuildID, err)
		return
	}
	log.Printf("Donation channel cleanup: deleted channel %s (#%s) in guild %s", c.ChannelID, name, c.GuildID)
}

// isUnknownChannelErr reports whether err means the channel no longer exists.
func isUnknownChannelErr(err error) bool {
	var restErr *discordgo.RESTError
	if !errors.As(err, &restErr) {
		return false
	}
	if restErr.Message != nil && restErr.Message.Code == discordgo.ErrCodeUnknownChannel {
		return true
	}
	return restErr.Response != nil && restErr.Response.StatusCode == http.StatusNotFound
}
