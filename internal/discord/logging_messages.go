package discord

import (
	"log"

	"github.com/bwmarrin/discordgo"
)

func sendStartLog(s *discordgo.Session, channelID, title, description string, color int) {
	if channelID == "" {
		return
	}

	embed := &discordgo.MessageEmbed{
		Title:       title,
		Description: description,
		Color:       color,
	}

	if _, err := s.ChannelMessageSendEmbed(channelID, embed); err != nil {
		log.Printf("Failed to send embed to channel %s: %v", channelID, err)
	}
}
