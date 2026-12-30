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
			Description: "Leave all competitions and stop tracking your accounts",
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:        discordgo.ApplicationCommandOptionUser,
					Name:        "user",
					Description: "The user to remove from competitions (admin only)",
					Required:    false,
				},
			},
		},
		Handler: func(s *discordgo.Session, i *discordgo.InteractionCreate) {
			if i.GuildID == "" {
				respondError(s, i.Interaction, fmt.Errorf("this command can only be used in a server"))
				return
			}

			targetUser, isOtherUser, err := getTargetUser(s, i, "user")
			if err != nil {
				respondError(s, i.Interaction, err)
				return
			}

			actorID, _ := interactionActorID(i)

			if err := respondDeferred(s, i.Interaction, "⏳ Leaving competitions..."); err != nil {
				log.Printf("Failed to defer exit interaction: %v", err)
				return
			}

			b.wg.Go(func() {
				ctx, cancel := cmdContext()
				defer cancel()
				if err := b.accountService.ExitCompetition(ctx, targetUser, i.GuildID); err != nil {
					editDeferredFailure(s, i.Interaction, "Failed to leave competitions", err)
					return
				}

				if isOtherUser {
					editDeferredContent(s, i.Interaction, fmt.Sprintf("✅ Removed <@%s> from all competitions.", targetUser))
					b.logAction(ctx, i.GuildID, fmt.Sprintf("🚪 <@%s> took out <@%s>, with all accounts", actorID, targetUser))
				} else {
					editDeferredContent(s, i.Interaction, "✅ Left all competitions.")
					b.logAction(ctx, i.GuildID, fmt.Sprintf("🚪 <@%s> left, with all accounts", targetUser))
				}
			})
		},
	}
}
