package discord

import (
	"context"
	"errors"
	"log"
	"strings"

	"osrs-events/internal/competition"

	"github.com/bwmarrin/discordgo"
)

// missingAccountIDPrefix starts the custom ID of the button under the private
// message about an account, and of its window. In a private chat Discord does not
// say which server it is about, so the server is in it too:
// "missing-account:<server>:<account>".
const missingAccountIDPrefix = "missing-account:"

const (
	missingAccountText = "Did you change the name? Until you fix it, its kills and XP do not count."
	colorMissing       = 0xFF9900
)

type missingAccountClick struct {
	guildID string
	ref     accountRef
}

func parseMissingAccountID(customID string) (missingAccountClick, bool) {
	text, ok := strings.CutPrefix(customID, missingAccountIDPrefix)
	if !ok {
		return missingAccountClick{}, false
	}
	guildID, account, _ := strings.Cut(text, ":")
	ref, ok := parseAccountRef(account)
	return missingAccountClick{guildID, ref}, ok
}

func missingAccountMessage(guildID string, ref accountRef, rsn string) (*discordgo.MessageEmbed, []discordgo.MessageComponent) {
	return &discordgo.MessageEmbed{
			Title:       truncateRunes(rsn+" is not on the hiscores", maxCardTitle),
			Description: missingAccountText,
			Color:       colorMissing,
		}, []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Change the name", Style: discordgo.SuccessButton, CustomID: missingAccountIDPrefix + guildID + ":" + ref.String()},
		}}}
}

// handleChangeName opens the window of Rename in the private chat, if the
// account still has the name that the message is about.
func (b *Bot) handleChangeName(s *discordgo.Session, i *discordgo.InteractionCreate, click missingAccountClick) {
	ctx, cancel := cmdContext()
	defer cancel()
	userID, _ := interactionActorID(i)
	accounts, err := b.accountService.Accounts(ctx, click.guildID, userID)
	if err != nil {
		respondError(s, i.Interaction, err)
		return
	}
	if account, ok := click.ref.in(accounts); ok {
		openWindow(s, i, renameWindow(i.MessageComponentData().CustomID, account.RSN))
		return
	}
	card, _ := solvedAlready(click)
	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseUpdateMessage,
		Data: &discordgo.InteractionResponseData{Embeds: []*discordgo.MessageEmbed{card}, Components: []discordgo.MessageComponent{}},
	}); err != nil {
		log.Printf("Failed to answer (%s): %v", interactionLabel(i.Interaction), withoutLink(err))
	}
}

// handleNewName renames the account and tells the result in the message itself.
func (b *Bot) handleNewName(s *discordgo.Session, i *discordgo.InteractionCreate, click missingAccountClick) {
	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseDeferredMessageUpdate}); err != nil {
		log.Printf("Failed to answer (%s): %v", interactionLabel(i.Interaction), withoutLink(err))
		return
	}
	b.wg.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), lookupAnswerTime)
		defer cancel()
		card, buttons := b.newNameResult(ctx, i, click)
		if _, err := s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Embeds: &[]*discordgo.MessageEmbed{card}, Components: &buttons}); err != nil {
			log.Printf("Failed to show the new name (%s): %v", interactionLabel(i.Interaction), withoutLink(err))
		}
	})
}

func (b *Bot) newNameResult(ctx context.Context, i *discordgo.InteractionCreate, click missingAccountClick) (*discordgo.MessageEmbed, []discordgo.MessageComponent) {
	userID, _ := interactionActorID(i)
	from, result, err := b.rename(ctx, click.guildID, userID, click.ref, windowField(i.ModalSubmitData(), accountNameField))
	card, buttons := missingAccountMessage(click.guildID, click.ref, click.ref.name)
	switch {
	case errors.Is(err, competition.ErrAccountGone):
		return solvedAlready(click)
	case err != nil:
		log.Printf("Failed (%s): %v", interactionLabel(i.Interaction), err)
		card.Description += "\n" + errorText("", err)
		return card, buttons
	case result.Problem != 0:
		card.Description += "\n" + refusedName(result, true)
		return card, buttons
	}
	b.renamedPrivately(ctx, i, click.guildID, renamedLine(from, result))
	text := "Its kills and XP count again."
	if result.Unchecked {
		text = checkedLater + "."
	}
	return &discordgo.MessageEmbed{
		Title:       truncateRunes(escapeMarkdown(from+" is now "+result.Name), maxCardTitle),
		Description: text,
		Color:       colorSolved,
	}, []discordgo.MessageComponent{}
}

// renamedPrivately tells the admins about a new name, if the bot knows that the
// member is still in the server.
func (b *Bot) renamedPrivately(ctx context.Context, i *discordgo.InteractionCreate, guildID, what string) {
	user, _ := interactionActor(i)
	member, err := b.members.find(ctx, guildID, user.ID)
	if err != nil {
		log.Printf("[Guild %s] The admins do not hear about the new name of an account of %s: %v", guildID, user.ID, err)
		return
	}
	if member == nil {
		member = &discordgo.Member{User: user}
	}
	owner := ownerFrom(guildID, member)
	owner.self = true
	b.accountsChanged(i, owner, what, colorRenamed)
}

func solvedAlready(click missingAccountClick) (*discordgo.MessageEmbed, []discordgo.MessageComponent) {
	card, _ := missingAccountMessage(click.guildID, click.ref, click.ref.name)
	card.Description = "This is solved already"
	return card, []discordgo.MessageComponent{}
}
