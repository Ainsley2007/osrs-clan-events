package discord

import (
	"context"
	"crypto/rand"
	"log"
	"time"

	"github.com/bwmarrin/discordgo"
)

// logActionTimeout limits how long a line for the log channel is tried again.
const logActionTimeout = time.Minute

// logAction writes a line in the log channel.
func (b *Bot) logAction(ctx context.Context, guildID, message string) {
	b.logReview(ctx, guildID, message, colorInfo)
}

// logReview writes a message in the log channel. It has its own time, because the
// work that the message is about may have used up that of ctx. It reports whether
// the message needs no other try: it is there, Discord refused it, or there is no
// log channel.
func (b *Bot) logReview(ctx context.Context, guildID, message string, color int) (done bool) {
	return b.logCard(ctx, guildID, adminEmbed(message, color))
}

// logCard is logReview for a whole card.
func (b *Bot) logCard(ctx context.Context, guildID string, embed *discordgo.MessageEmbed) (done bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), logActionTimeout)
	defer cancel()
	guild, err := b.guildService.EnsureGuild(ctx, guildID)
	if err != nil {
		log.Printf("[Guild %s] Failed to load guild for log channel message: %v", guildID, err)
		return false
	}
	if guild.LogChannelID == "" {
		return true
	}

	endpoint := discordgo.EndpointChannelMessages(guild.LogChannelID)
	nonce := rand.Text()[:maxNonceLength] // an earlier try without an answer may have arrived
	err = b.insist(ctx, endpoint, func() error {
		return b.api.sendWithNonce(ctx, guild.LogChannelID, endpoint, nonce, &discordgo.MessageSend{Embeds: []*discordgo.MessageEmbed{embed}})
	})
	if err != nil {
		log.Printf("[Guild %s] Failed to send to log channel %s: %v", guildID, guild.LogChannelID, err)
	}
	return err == nil || isRefused(err)
}
