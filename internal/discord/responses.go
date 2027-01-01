package discord

import (
	"errors"
	"fmt"
	"log"
	"net/url"

	"osrs-events/internal/usererr"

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

const (
	errAdminsOnly  = usererr.Error("Only admins can do that")
	errNotInServer = usererr.Error("This works in a server only")

	somethingWrong = "❌ Something went wrong in the bot. Try again in a minute"
)

// errorText tells the reader why something did not work. Only an error that is
// written for them is shown; "what" can stand before it, such as "Not added".
func errorText(what string, err error) string {
	text, ok := usererr.Text(err)
	if !ok {
		return somethingWrong
	}
	if what != "" {
		text = what + ": " + text
	}
	return "❌ " + text
}

// withoutLink returns the cause of an error from answering an interaction. The
// web address in it has the token that answers it.
func withoutLink(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

// respondError logs err and tells the user about it in an ephemeral reply.
func respondError(s *discordgo.Session, i *discordgo.Interaction, err error) {
	log.Printf("Command failed (%s): %v", interactionLabel(i), err)
	respondEphemeral(s, i, errorText("", err))
}

func respondEphemeral(s *discordgo.Session, i *discordgo.Interaction, message string) {
	if err := s.InteractionRespond(i, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Content: message,
			Flags:   discordgo.MessageFlagsEphemeral,
		},
	}); err != nil {
		log.Printf("Failed to respond to interaction: %v", withoutLink(withoutLink(err)))
	}
}

// respondDeferred sends a deferred response (use within 3s) so the work can continue async.
// Call editDeferredContent afterwards to update with the final result.
func respondDeferred(s *discordgo.Session, i *discordgo.Interaction) error {
	return s.InteractionRespond(i, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Flags: discordgo.MessageFlagsEphemeral,
		},
	})
}

// editDeferredError logs err and tells the user about it in the deferred reply,
// after what did not happen.
func editDeferredError(s *discordgo.Session, i *discordgo.Interaction, what string, err error) {
	log.Printf("Command failed (%s): %v", interactionLabel(i), err)
	editDeferredContent(s, i, errorText(what, err))
}

func editDeferredCard(s *discordgo.Session, i *discordgo.Interaction, card *discordgo.MessageEmbed) {
	if _, err := s.InteractionResponseEdit(i, &discordgo.WebhookEdit{Embeds: &[]*discordgo.MessageEmbed{card}}); err != nil {
		log.Printf("Failed to edit deferred response (%s): %v", interactionLabel(i), withoutLink(err))
	}
}

func editDeferredContent(s *discordgo.Session, i *discordgo.Interaction, content string) {
	if _, err := s.InteractionResponseEdit(i, &discordgo.WebhookEdit{Content: &content}); err != nil {
		log.Printf("Failed to edit deferred response (%s): %v", interactionLabel(i), withoutLink(err))
	}
}
