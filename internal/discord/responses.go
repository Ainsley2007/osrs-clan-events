package discord

import (
	"fmt"
	"log"

	"github.com/bwmarrin/discordgo"
)

// interactionLabel describes an interaction for logs: the command, button
// or window, guild and user, so an error line can be traced back to who ran what.
func interactionLabel(i *discordgo.Interaction) string {
	command := "?"
	if i.Type == discordgo.InteractionApplicationCommand || i.Type == discordgo.InteractionApplicationCommandAutocomplete {
		command = i.ApplicationCommandData().Name
	}
	if i.Type == discordgo.InteractionMessageComponent {
		command = "button " + i.MessageComponentData().CustomID
	}
	if i.Type == discordgo.InteractionModalSubmit {
		command = "window " + i.ModalSubmitData().CustomID
	}
	userID := ""
	if i.Member != nil && i.Member.User != nil {
		userID = i.Member.User.ID
	} else if i.User != nil {
		userID = i.User.ID
	}
	return fmt.Sprintf("command=%s guild=%s user=%s", command, i.GuildID, userID)
}

// respondError logs err and shows it to the user as an ephemeral reply.
func respondError(s *discordgo.Session, i *discordgo.Interaction, err error) {
	log.Printf("Command failed (%s): %v", interactionLabel(i), err)
	if respondErr := s.InteractionRespond(i, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Content: fmt.Sprintf("❌ An error occurred: %v", err),
			Flags:   discordgo.MessageFlagsEphemeral,
		},
	}); respondErr != nil {
		log.Printf("Failed to send error response: %v", respondErr)
	}
}

func respondSuccess(s *discordgo.Session, i *discordgo.Interaction, message string) {
	if err := s.InteractionRespond(i, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Content: message,
			Flags:   discordgo.MessageFlagsEphemeral,
		},
	}); err != nil {
		log.Printf("Failed to respond to interaction: %v", err)
	}
}

// respondDeferred sends a deferred response (use within 3s) so the work can continue async.
// Call editDeferredContent afterwards to update with the final result.
func respondDeferred(s *discordgo.Session, i *discordgo.Interaction, loadingMessage string) error {
	return s.InteractionRespond(i, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Content: loadingMessage,
			Flags:   discordgo.MessageFlagsEphemeral,
		},
	})
}

// editDeferredWithError logs err and shows it in the deferred reply.
func editDeferredWithError(s *discordgo.Session, i *discordgo.Interaction, err error) {
	editDeferredFailure(s, i, "An error occurred", err)
}

// editDeferredFailure logs err and replaces the deferred reply with
// "❌ <summary>: <err>".
func editDeferredFailure(s *discordgo.Session, i *discordgo.Interaction, summary string, err error) {
	log.Printf("Command failed (%s): %s: %v", interactionLabel(i), summary, err)
	content := fmt.Sprintf("❌ %s: %v", summary, err)
	if _, e := s.InteractionResponseEdit(i, &discordgo.WebhookEdit{Content: &content}); e != nil {
		log.Printf("Failed to edit deferred error response (%s): %v", interactionLabel(i), e)
	}
}

func editDeferredContent(s *discordgo.Session, i *discordgo.Interaction, content string) {
	if _, err := s.InteractionResponseEdit(i, &discordgo.WebhookEdit{Content: &content}); err != nil {
		log.Printf("Failed to edit deferred response: %v", err)
	}
}
