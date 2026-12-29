package discord

import (
	"fmt"
	"log"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) setupLoggingChannelCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:                     "setup-logging-channel",
			Description:              "Set the channel where important logging messages will be sent",
			DefaultMemberPermissions: ptr(int64(discordgo.PermissionAdministrator)),
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:        discordgo.ApplicationCommandOptionChannel,
					Name:        "channel",
					Description: "The channel to use for logging",
					Required:    true,
				},
			},
		},
		Handler: func(s *discordgo.Session, i *discordgo.InteractionCreate) {
			if i.GuildID == "" {
				respondError(s, i.Interaction, fmt.Errorf("this command can only be used in a server"))
				return
			}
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
				respondError(s, i.Interaction, fmt.Errorf("channel option is required"))
				return
			}
			if err := respondDeferred(s, i.Interaction, "⏳ Testing the channel..."); err != nil {
				log.Printf("Failed to defer setup-logging-channel interaction: %v", err)
				return
			}

			ctx, cancel := cmdContext()
			defer cancel()
			if err := b.api.sendEmbed(ctx, channelID, adminEmbed("✅ The bot sends its admin messages here.", colorInfo)); err != nil {
				editDeferredFailure(s, i.Interaction, fmt.Sprintf("The bot has no access to <#%s>, so the logging channel stays as it was", channelID), err)
				return
			}
			if err := b.guildService.UpdateLogChannel(ctx, i.GuildID, channelID); err != nil {
				editDeferredWithError(s, i.Interaction, err)
				return
			}
			editDeferredContent(s, i.Interaction, fmt.Sprintf("✅ Logging channel set to <#%s>", channelID))
		},
	}
}
