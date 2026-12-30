package discord

import (
	"fmt"
	"log"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) renameCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:        "rename",
			Description: "Change the name of an account",
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:         discordgo.ApplicationCommandOptionString,
					Name:         "current-rsn",
					Description:  "The name that the bot has now",
					Required:     true,
					Autocomplete: true,
				},
				{
					Type:        discordgo.ApplicationCommandOptionString,
					Name:        "new-rsn",
					Description: "The new name in the game",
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

			var currentRSN, newRSN string
			for _, opt := range data.Options {
				switch opt.Name {
				case "current-rsn":
					currentRSN = opt.StringValue()
				case "new-rsn":
					newRSN = opt.StringValue()
				}
			}

			targetUser, isOtherUser, err := getTargetUser(s, i, "user")
			if err != nil {
				respondError(s, i.Interaction, err)
				return
			}

			actorID, _ := interactionActorID(i)

			if err := respondDeferred(s, i.Interaction); err != nil {
				log.Printf("Failed to defer rename interaction: %v", err)
				return
			}

			b.wg.Go(func() {
				ctx, cancel := cmdContext()
				defer cancel()
				if err := b.accountService.RenameAccount(ctx, targetUser, i.GuildID, currentRSN, newRSN); err != nil {
					editDeferredError(s, i.Interaction, "Not renamed", withAccountOwner(err, currentRSN, targetUser, isOtherUser))
					return
				}

				if isOtherUser {
					editDeferredContent(s, i.Interaction, fmt.Sprintf("✅ Renamed `%s` to `%s` for <@%s>", currentRSN, newRSN, targetUser))
					b.logAction(ctx, i.GuildID, fmt.Sprintf("✏️ <@%s> renamed account `%s` → `%s` for <@%s>", actorID, currentRSN, newRSN, targetUser))
				} else {
					editDeferredContent(s, i.Interaction, fmt.Sprintf("✅ Renamed `%s` to `%s`", currentRSN, newRSN))
					b.logAction(ctx, i.GuildID, fmt.Sprintf("✏️ <@%s> renamed account `%s` → `%s`", targetUser, currentRSN, newRSN))
				}
			})
		},
	}
}
