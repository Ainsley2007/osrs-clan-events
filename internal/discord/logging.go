package discord

import (
	"context"
	"log"
	"time"

	"osrs-events/internal/clock"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) logAction(ctx context.Context, guildID, message string) {
	guild, err := b.guildService.EnsureGuild(ctx, guildID)
	if err != nil {
		log.Printf("[Guild %s] Failed to load guild for log channel message: %v", guildID, err)
		return
	}
	if guild.LogChannelID == "" {
		return
	}

	embed := &discordgo.MessageEmbed{
		Description: message,
		Color:       0x5865F2,
		Timestamp:   clock.Now().Format(time.RFC3339),
	}

	if _, err := b.session.ChannelMessageSendEmbed(guild.LogChannelID, embed); err != nil {
		log.Printf("[Guild %s] Failed to send to log channel %s: %v", guildID, guild.LogChannelID, err)
	}
}
