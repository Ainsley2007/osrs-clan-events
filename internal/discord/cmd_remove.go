package discord

import (
	"errors"
	"fmt"
	"log"
	"strings"

	"osrs-events/internal/competition"
	"osrs-events/internal/usererr"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) removeCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:        "remove",
			Description: "Take out one of your accounts",
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:         discordgo.ApplicationCommandOptionString,
					Name:         "rsn",
					Description:  "The account to take out",
					Required:     true,
					Autocomplete: true,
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

			actorID, _ := interactionActorID(i)

			if err := respondDeferred(s, i.Interaction); err != nil {
				log.Printf("Failed to defer remove interaction: %v", err)
				return
			}

			b.wg.Go(func() {
				ctx, cancel := cmdContext()
				defer cancel()
				removed, err := b.accountService.RemoveAccount(ctx, targetUser, i.GuildID, rsn)
				if err != nil {
					editDeferredError(s, i.Interaction, "Not removed", withAccountOwner(err, rsn, targetUser, isOtherUser))
					return
				}
				editDeferredContent(s, i.Interaction, fmt.Sprintf("✅ `%s`%s is removed", removed, ofMember(targetUser, isOtherUser)))

				if isOtherUser {
					b.logAction(ctx, i.GuildID, fmt.Sprintf("➖ <@%s> removed account `%s` from <@%s>", actorID, removed, targetUser))
				} else {
					b.logAction(ctx, i.GuildID, fmt.Sprintf("➖ <@%s> removed account `%s`", targetUser, removed))
				}
			})
		},
	}
}

// withAccountOwner tells who does not have the account, if that is what went wrong.
func withAccountOwner(err error, rsn, userID string, isOtherUser bool) error {
	rsn = strings.TrimSpace(rsn)
	switch {
	case !errors.Is(err, competition.ErrAccountNotFound):
		return err
	case isOtherUser:
		return usererr.New("<@%s> has no account `%s` here", userID, rsn)
	}
	return usererr.New("you have no account `%s` here", rsn)
}
