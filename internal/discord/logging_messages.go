package discord

import (
	"fmt"
	"log"
	"time"

	"osrs-events/internal/clock"

	"github.com/bwmarrin/discordgo"
)

func sendCompetitionStartedLog(s *discordgo.Session, channelID string, botwBoss, sotwSkill string, botwWeek, sotwWeek int, ends time.Time, startedBy string) {
	if channelID == "" {
		return
	}

	embed := &discordgo.MessageEmbed{
		Title: "✅ Competitions Started",
		Description: fmt.Sprintf("**BOTW:** %s (Week %d)\n**SOTW:** %s (Week %d)\n**Ends:** <t:%d:F>\n\nStarted by: <@%s>",
			botwBoss, botwWeek, sotwSkill, sotwWeek, ends.Unix(), startedBy),
		Color:     0x00AA00,
		Timestamp: clock.Now().Format(time.RFC3339),
	}

	if _, err := s.ChannelMessageSendEmbed(channelID, embed); err != nil {
		log.Printf("Failed to send embed to channel %s: %v", channelID, err)
	}
}

func sendCompetitionStoppedLog(s *discordgo.Session, channelID string, stoppedEvents []string, botwPoints, sotwPoints int, stoppedBy string) {
	if channelID == "" {
		return
	}

	description := "**Stopped Competitions:**\n"
	for _, eventDesc := range stoppedEvents {
		description += eventDesc + "\n"
	}
	description += fmt.Sprintf("\n**Points Awarded:**\n- BOTW: %d participants\n- SOTW: %d participants\n\nStopped by: <@%s>",
		botwPoints, sotwPoints, stoppedBy)

	embed := &discordgo.MessageEmbed{
		Title:       "🛑 Competitions Stopped",
		Description: description,
		Color:       0xFF6600,
		Timestamp:   clock.Now().Format(time.RFC3339),
	}

	if _, err := s.ChannelMessageSendEmbed(channelID, embed); err != nil {
		log.Printf("Failed to send embed to channel %s: %v", channelID, err)
	}
}
