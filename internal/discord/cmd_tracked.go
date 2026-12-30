package discord

import (
	"fmt"
	"log"
	"strings"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) trackedCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:        "tracked",
			Description: "Show your accounts",
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:        discordgo.ApplicationCommandOptionUser,
					Name:        "user",
					Description: "Whose accounts to show (admins)",
					Required:    false,
				},
			},
		},
		Handler: func(s *discordgo.Session, i *discordgo.InteractionCreate) {
			ctx, cancel := cmdContext()
			defer cancel()

			if i.GuildID == "" {
				respondError(s, i.Interaction, errNotInServer)
				return
			}

			targetUser, isOtherUser, err := getTargetUser(s, i, "user")
			if err != nil {
				respondError(s, i.Interaction, err)
				return
			}

			accounts, err := b.accountService.TrackedAccounts(ctx, targetUser)
			if err != nil {
				respondError(s, i.Interaction, err)
				return
			}

			title, empty := "Your accounts", "None yet. Join with `/add`"
			if isOtherUser {
				name, err := b.memberName(i.GuildID, targetUser)
				if err != nil {
					respondError(s, i.Interaction, err)
					return
				}
				title, empty = "Accounts of "+escapeMarkdown(name), "None yet"
			}
			var lines []string
			for _, account := range accounts {
				if account.IsActive {
					lines = append(lines, fmt.Sprintf("✅ `%s`", account.RSN))
				} else {
					lines = append(lines, fmt.Sprintf("⚠️ `%s` · not on the hiscores", account.RSN))
				}
			}
			if len(lines) == 0 {
				lines = []string{empty}
			}

			if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
				Type: discordgo.InteractionResponseChannelMessageWithSource,
				Data: &discordgo.InteractionResponseData{
					Embeds: []*discordgo.MessageEmbed{{Title: title, Description: strings.Join(lines, "\n"), Color: colorInfo}},
					Flags:  discordgo.MessageFlagsEphemeral,
				},
			}); err != nil {
				log.Printf("Failed to respond to interaction: %v", err)
			}
		},
	}
}

// memberName returns the name of a user in a guild, also if they are not in it
// any more.
func (b *Bot) memberName(guildID, userID string) (string, error) {
	member, err := b.session.GuildMember(guildID, userID)
	if err == nil {
		return guildMemberDisplayName(member), nil
	}
	if !isNoMemberErr(err) {
		return "", fmt.Errorf("load member %s: %w", userID, err)
	}
	user, err := b.session.User(userID)
	if err != nil {
		return "", fmt.Errorf("load user %s: %w", userID, err)
	}
	return user.Username, nil
}
