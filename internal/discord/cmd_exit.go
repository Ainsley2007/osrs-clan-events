package discord

import (
	"fmt"
	"log"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) exitCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:        "exit",
			Description: "Stop taking part, with all your accounts",
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:        discordgo.ApplicationCommandOptionUser,
					Name:        "user",
					Description: "Who stops taking part (admins)",
					Required:    false,
				},
			},
		},
		Handler: func(s *discordgo.Session, i *discordgo.InteractionCreate) {
			if i.GuildID == "" {
				respondError(s, i.Interaction, errNotInServer)
				return
			}

			targetUser, isOtherUser, err := getTargetUser(s, i, "user")
			if err != nil {
				respondError(s, i.Interaction, err)
				return
			}

			actorID, _ := interactionActorID(i)

			if err := respondDeferred(s, i.Interaction); err != nil {
				log.Printf("Failed to defer exit interaction: %v", err)
				return
			}

			b.wg.Go(func() {
				ctx, cancel := cmdContext()
				defer cancel()
				if err := b.accountService.ExitCompetition(ctx, targetUser, i.GuildID); err != nil {
					editDeferredError(s, i.Interaction, "", err)
					return
				}

				if isOtherUser {
					editDeferredContent(s, i.Interaction, fmt.Sprintf("✅ <@%s> is out, with all accounts", targetUser))
					b.logAction(ctx, i.GuildID, fmt.Sprintf("🚪 <@%s> took out <@%s>, with all accounts", actorID, targetUser))
				} else {
					editDeferredContent(s, i.Interaction, "✅ You left, with all your accounts")
					b.logAction(ctx, i.GuildID, fmt.Sprintf("🚪 <@%s> left, with all accounts", targetUser))
				}
			})
		},
	}
}
