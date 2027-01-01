package discord

import (
	"errors"
	"fmt"
	"log"

	"osrs-events/internal/usererr"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) setupLoggingChannelCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:                     "setup-logging-channel",
			Description:              "Choose the channel for admin messages (admins)",
			DefaultMemberPermissions: ptr(int64(discordgo.PermissionAdministrator)),
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:        discordgo.ApplicationCommandOptionChannel,
					Name:        "channel",
					Description: "Where the bot sends its admin messages",
					Required:    true,
				},
			},
		},
		Handler: func(s *discordgo.Session, i *discordgo.InteractionCreate) {
			if _, ok := requireAdmin(s, i); !ok {
				return
			}

			var channelID string
			for _, opt := range i.ApplicationCommandData().Options {
				if opt.Name == "channel" {
					channelID = opt.ChannelValue(nil).ID
				}
			}
			if channelID == "" {
				respondError(s, i.Interaction, errors.New("channel option is required"))
				return
			}
			if err := respondDeferred(s, i.Interaction); err != nil {
				log.Printf("Failed to defer setup-logging-channel interaction: %v", withoutLink(withoutLink(err)))
				return
			}

			ctx, cancel := cmdContext()
			defer cancel()
			if err := b.api.sendEmbed(ctx, channelID, adminEmbed("✅ The bot sends its admin messages here.", colorInfo)); err != nil {
				editDeferredError(s, i.Interaction, "", usererr.New("The bot has no access to <#%s>, so nothing changed: %v", channelID, err))
				return
			}
			if err := b.guildService.UpdateLogChannel(ctx, i.GuildID, channelID); err != nil {
				editDeferredError(s, i.Interaction, "", err)
				return
			}
			editDeferredContent(s, i.Interaction, fmt.Sprintf("✅ Admin messages go to <#%s> now", channelID))
		},
	}
}
