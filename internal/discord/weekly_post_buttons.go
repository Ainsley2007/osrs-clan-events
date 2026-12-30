package discord

import (
	"log"

	"github.com/bwmarrin/discordgo"
)

// The custom IDs of the buttons under the weekly post and of the window behind
// Join. They can never change: a post can be older than the version that answers.
const (
	joinButton   = "weekly-join"
	myRankButton = "weekly-rank"
	joinWindow   = "weekly-join-window"
	accountField = "account"
)

// maxAccountName is the length of the longest name in the game.
const maxAccountName = 12

// weeklyPostButtons do what /add and /rank do. Members may not write in the
// channel of the weekly post, and there Discord only lets them use buttons.
func weeklyPostButtons() []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Join", Style: discordgo.SuccessButton, CustomID: joinButton},
		discordgo.Button{Label: "My rank", Style: discordgo.SecondaryButton, CustomID: myRankButton},
	}}}
}

// handleJoinButton opens the window. Discord only takes one as the first answer
// to a click.
func (b *Bot) handleJoinButton(s *discordgo.Session, i *discordgo.InteractionCreate) {
	err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseModal,
		Data: &discordgo.InteractionResponseData{
			CustomID: joinWindow,
			Title:    "Join",
			Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
				discordgo.TextInput{CustomID: accountField, Label: "Your account name in the game", Style: discordgo.TextInputShort, Required: true, MaxLength: maxAccountName},
			}}},
		},
	})
	if err != nil {
		log.Printf("Failed to open the window (%s): %v", interactionLabel(i.Interaction), err)
	}
}

func (b *Bot) handleJoinWindow(s *discordgo.Session, i *discordgo.InteractionCreate) {
	actor, ok := requireGuildActor(s, i)
	if !ok {
		return
	}
	b.addAccount(s, i, actor.ID, false, windowField(i.ModalSubmitData(), accountField))
}

// windowField returns what someone typed in a field of a window.
func windowField(data discordgo.ModalSubmitInteractionData, customID string) string {
	for _, component := range data.Components {
		row, ok := component.(*discordgo.ActionsRow)
		if !ok {
			continue
		}
		for _, field := range row.Components {
			if input, ok := field.(*discordgo.TextInput); ok && input.CustomID == customID {
				return input.Value
			}
		}
	}
	return ""
}
