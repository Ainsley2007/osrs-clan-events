package discord

import (
	"context"
	"log"
	"time"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) logAction(ctx context.Context, guildID, message string) {
	guild, err := b.guildService.GetOrCreateGuild(ctx, guildID)
	if err != nil || guild.LogChannelID == "" {
		return
	}

	embed := &discordgo.MessageEmbed{
		Description: message,
		Color:       0x5865F2,
		Timestamp:   time.Now().UTC().Format(time.RFC3339),
	}

	b.session.ChannelMessageSendEmbed(guild.LogChannelID, embed)
}

func logAction(s *discordgo.Session, channelID, title, description string, color int) {
	if channelID == "" {
		return
	}

	embed := &discordgo.MessageEmbed{
		Title:       title,
		Description: description,
		Color:       color,
		Timestamp:   time.Now().UTC().Format(time.RFC3339),
	}

	if _, err := s.ChannelMessageSendEmbed(channelID, embed); err != nil {
		log.Printf("Failed to send embed to channel %s: %v", channelID, err)
	}
}
