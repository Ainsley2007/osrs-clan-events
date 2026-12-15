package discord

import (
	"context"
	"fmt"
	"strings"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/services"

	"github.com/bwmarrin/discordgo"
)

// donationBoardStore is the storage donationBoard needs.
type donationBoardStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	UpdateDonationMessageID(ctx context.Context, guildID, messageID string) error
}

// donationBoard keeps the donation leaderboard message up to date.
type donationBoard struct {
	donations *services.DonationService
	store     donationBoardStore
	session   *discordgo.Session
}

// sessionUserNames looks up Discord usernames through the session. It
// implements services.UserNamer.
type sessionUserNames struct{ session *discordgo.Session }

func (n sessionUserNames) UserName(discordUserID string) (string, error) {
	user, err := n.session.User(discordUserID)
	if err != nil {
		return "", err
	}
	return user.Username, nil
}

func newDonationBoard(donations *services.DonationService, store donationBoardStore, session *discordgo.Session) *donationBoard {
	return &donationBoard{donations: donations, store: store, session: session}
}

// CreateOrUpdateLeaderboard posts the donation leaderboard, or edits the
// existing message if there is one.
func (s *donationBoard) CreateOrUpdateLeaderboard(ctx context.Context, guildID string) error {
	guild, err := s.store.Guild(ctx, guildID)
	if err != nil {
		return fmt.Errorf("get guild: %w", err)
	}

	if guild.DonationChannelID == "" {
		return fmt.Errorf("donation channel not set")
	}

	embed, err := s.buildDonationLeaderboardEmbed(ctx, guildID)
	if err != nil {
		return fmt.Errorf("build leaderboard embed: %w", err)
	}

	if guild.DonationMsgID == "" {
		msg, err := s.session.ChannelMessageSendEmbed(guild.DonationChannelID, embed)
		if err != nil {
			return fmt.Errorf("create leaderboard message: %w", err)
		}
		if err := s.store.UpdateDonationMessageID(ctx, guildID, msg.ID); err != nil {
			return fmt.Errorf("save message ID: %w", err)
		}
	} else {
		_, err = s.session.ChannelMessageEditEmbed(guild.DonationChannelID, guild.DonationMsgID, embed)
		if err != nil {
			return fmt.Errorf("update leaderboard message: %w", err)
		}
	}

	return nil
}

// UpdateLeaderboard is an alias for CreateOrUpdateLeaderboard.
func (s *donationBoard) UpdateLeaderboard(ctx context.Context, guildID string) error {
	return s.CreateOrUpdateLeaderboard(ctx, guildID)
}

func (s *donationBoard) buildDonationLeaderboardEmbed(ctx context.Context, guildID string) (*discordgo.MessageEmbed, error) {
	entries, err := s.donations.DonationLeaderboard(ctx, guildID)
	if err != nil {
		return nil, err
	}

	summary, err := s.donations.FundsSummary(ctx, guildID)
	if err != nil {
		return nil, err
	}

	var description strings.Builder
	description.WriteString("**Summary:**\n")
	description.WriteString(fmt.Sprintf("Total Contributed to Fund: `%s`\n", formatAmountM(summary.TotalDonated)))
	description.WriteString(fmt.Sprintf("Total Spent from Fund: `%s`\n", formatAmountM(summary.TotalSpent)))
	description.WriteString(fmt.Sprintf("Available Fund: `%s`\n\n", formatAmountM(summary.Available)))

	if len(entries) == 0 {
		description.WriteString("No donations yet.")
	} else {
		description.WriteString("**Top Donators:**\n\n")
		for i, entry := range entries {
			if i >= 20 {
				break
			}

			var rankPrefix string
			switch entry.CurrentRank {
			case 1:
				rankPrefix = "🥇"
			case 2:
				rankPrefix = "🥈"
			case 3:
				rankPrefix = "🥉"
			default:
				rankPrefix = fmt.Sprintf("**%d.**", entry.CurrentRank)
			}

			description.WriteString(fmt.Sprintf("%s <@%s> - `%s`\n", rankPrefix, entry.DiscordID, formatAmountM(entry.TotalAmount)))

			if i < len(entries)-1 && i < 19 {
				description.WriteString("\n")
			}
		}

		if len(entries) > 20 {
			description.WriteString(fmt.Sprintf("\n... and %s more", formatNumber(int64(len(entries)-20))))
		}
	}

	now := time.Now().UTC()
	return &discordgo.MessageEmbed{
		Title:       "💰 Donation Leaderboard",
		Description: description.String(),
		Color:       0xFFD700,
		Timestamp:   now.Format(time.RFC3339),
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Last updated",
		},
	}, nil
}
