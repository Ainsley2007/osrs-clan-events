package discord

import (
	"log"

	"github.com/bwmarrin/discordgo"
)

func sendStartLog(s *discordgo.Session, channelID, text string, color int) {
	if channelID == "" {
		return
	}

	if _, err := s.ChannelMessageSendEmbed(channelID, adminEmbed(text, color)); err != nil {
		log.Printf("Failed to send embed to channel %s: %v", channelID, err)
	}
}
