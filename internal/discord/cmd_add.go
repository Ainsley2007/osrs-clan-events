package discord

import (
	"fmt"
	"log"
	"strings"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) addAccountCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:        "add",
			Description: "Join with your OSRS account",
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:        discordgo.ApplicationCommandOptionString,
					Name:        "rsn",
					Description: "The name of the account in the game",
					Required:    true,
				},
				{
					Type:        discordgo.ApplicationCommandOptionUser,
					Name:        "user",
					Description: "Whose account it is (admins)",
					Required:    false,
				},
			},
		},
		Handler: func(s *discordgo.Session, i *discordgo.InteractionCreate) {
			data := i.ApplicationCommandData()

			if i.GuildID == "" {
				respondError(s, i.Interaction, errNotInServer)
				return
			}

			var rsn string
			for _, opt := range data.Options {
				if opt.Name == "rsn" {
					rsn = opt.StringValue()
					break
				}
			}

			targetUser, isOtherUser, err := getTargetUser(s, i, "user")
			if err != nil {
				respondError(s, i.Interaction, err)
				return
			}

			b.addAccount(s, i, targetUser, isOtherUser, rsn)
		},
	}
}

// addAccount answers the command or the window with which someone adds an account.
func (b *Bot) addAccount(s *discordgo.Session, i *discordgo.InteractionCreate, targetUser string, isOtherUser bool, rsn string) {
	actorID, _ := interactionActorID(i)
	rsn = strings.TrimSpace(rsn)

	if err := respondDeferred(s, i.Interaction); err != nil {
		log.Printf("Failed to defer add interaction: %v", err)
		return
	}

	b.wg.Go(func() {
		ctx, cancel := cmdContext()
		defer cancel()
		if _, err := b.accountService.AddAccount(ctx, targetUser, i.GuildID, rsn); err != nil {
			editDeferredError(s, i.Interaction, "Not added", err)
			return
		}
		editDeferredContent(s, i.Interaction, fmt.Sprintf("✅ `%s`%s takes part now", rsn, ofMember(targetUser, isOtherUser)))

		if isOtherUser {
			b.logAction(ctx, i.GuildID, fmt.Sprintf("➕ <@%s> added account `%s` for <@%s>", actorID, rsn, targetUser))
		} else {
			b.logAction(ctx, i.GuildID, fmt.Sprintf("➕ <@%s> added account `%s`", targetUser, rsn))
		}
	})
}

// ofMember names whose account it is, if that is not the one who asks.
func ofMember(userID string, isOtherUser bool) string {
	if !isOtherUser {
		return ""
	}
	return " of <@" + userID + ">"
}
