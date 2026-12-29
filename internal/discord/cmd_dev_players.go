package discord

import (
	"errors"
	"fmt"
	"log"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) devPlayersCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:                     "dev-players",
			Description:              "Add or remove the test players of the dev bot (admin only)",
			DefaultMemberPermissions: ptr(int64(discordgo.PermissionAdministrator)),
			Options: []*discordgo.ApplicationCommandOption{{
				Type:        discordgo.ApplicationCommandOptionString,
				Name:        "action",
				Description: "Add 12 made-up members, or remove them with everything stored about them",
				Required:    true,
				Choices: []*discordgo.ApplicationCommandOptionChoice{
					{Name: "add", Value: "add"},
					{Name: "remove", Value: "remove"},
				},
			}},
		},
		Handler: b.handleDevPlayers,
	}
}

func (b *Bot) handleDevPlayers(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.GuildID == "" {
		respondError(s, i.Interaction, errors.New("this command can only be used in a server"))
		return
	}
	actor, ok := requireAdmin(s, i)
	if !ok {
		return
	}
	run := b.devPlayers.Add
	done, logged := "✅ %d test players take part. `/dev-jump` gives them kills and XP.", "🧪 <@%s> added the test players."
	if i.ApplicationCommandData().Options[0].StringValue() == "remove" {
		run = b.devPlayers.Remove
		done, logged = "✅ Removed %d test players, with everything stored about them.", "🧪 <@%s> removed the test players."
	}
	if err := respondDeferred(s, i.Interaction, "⏳ Working on the test players..."); err != nil {
		log.Printf("Failed to defer dev-players interaction: %v", err)
		return
	}

	b.wg.Go(func() {
		ctx, cancel := cmdContext()
		defer cancel()
		count, err := run(ctx, i.GuildID)
		if err != nil {
			editDeferredWithError(s, i.Interaction, err)
			return
		}
		b.leaderboardService.RefreshLeaderboards(ctx, i.GuildID)
		editDeferredContent(s, i.Interaction, fmt.Sprintf(done, count))
		b.logAction(ctx, i.GuildID, fmt.Sprintf(logged, actor.ID))
	})
}
