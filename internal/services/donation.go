package services

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"osrs-events/internal/database"

	"github.com/bwmarrin/discordgo"
)

// DonationService records clan bank donations and spending and keeps the
// donation leaderboard message up to date.
type DonationService struct {
	store   DonationStore
	session *discordgo.Session
	logger  Logger
}

// NewDonationService returns a DonationService.
func NewDonationService(store DonationStore, session *discordgo.Session, logger Logger) *DonationService {
	return &DonationService{
		store:   store,
		session: session,
		logger:  logger,
	}
}

// DonationLeaderboardEntry is one row of the donation leaderboard.
type DonationLeaderboardEntry struct {
	DiscordID   string
	DiscordName string
	TotalAmount int64
	CurrentRank int
}

// FundsSummary is the clan bank balance: total donated, total spent and
// what is left.
type FundsSummary struct {
	TotalDonated int64
	TotalSpent   int64
	Available    int64
}

// AddDonation records a donation by userID.
func (s *DonationService) AddDonation(ctx context.Context, guildID, userID string, amountGP int64, createdBy string) error {
	if amountGP <= 0 {
		return fmt.Errorf("donation amount must be positive")
	}

	donation := &database.Donation{
		GuildID:       guildID,
		DiscordUserID: userID,
		Amount:        amountGP,
		CreatedAt:     time.Now().UTC(),
		CreatedBy:     createdBy,
	}

	return s.store.SaveDonation(ctx, donation)
}

// UseFunds records money spent from the clan bank.
func (s *DonationService) UseFunds(ctx context.Context, guildID string, amountGP int64, description string, createdBy string) error {
	if amountGP <= 0 {
		return fmt.Errorf("amount must be positive")
	}

	summary, err := s.FundsSummary(ctx, guildID)
	if err != nil {
		return fmt.Errorf("get funds summary: %w", err)
	}

	if summary.Available < amountGP {
		return fmt.Errorf("insufficient funds: available %s, requested %s", formatAmountM(summary.Available), formatAmountM(amountGP))
	}

	spending := &database.DonationSpending{
		GuildID:     guildID,
		Amount:      amountGP,
		Description: description,
		CreatedAt:   time.Now().UTC(),
		CreatedBy:   createdBy,
	}

	return s.store.SaveDonationSpending(ctx, spending)
}

// FundsSummary returns the guild's clan bank balance.
func (s *DonationService) FundsSummary(ctx context.Context, guildID string) (*FundsSummary, error) {
	donations, err := s.store.DonationsByGuild(ctx, guildID)
	if err != nil {
		return nil, fmt.Errorf("get donations: %w", err)
	}

	var totalDonated int64
	for _, d := range donations {
		totalDonated += d.Amount
	}

	totalSpent, err := s.store.TotalSpent(ctx, guildID)
	if err != nil {
		return nil, fmt.Errorf("get total spent: %w", err)
	}

	return &FundsSummary{
		TotalDonated: totalDonated,
		TotalSpent:   totalSpent,
		Available:    totalDonated - totalSpent,
	}, nil
}

// DonationLeaderboard returns donors ranked by total donated.
func (s *DonationService) DonationLeaderboard(ctx context.Context, guildID string) ([]DonationLeaderboardEntry, error) {
	donations, err := s.store.DonationsByGuild(ctx, guildID)
	if err != nil {
		return nil, fmt.Errorf("get donations: %w", err)
	}

	userTotals := make(map[string]int64)
	for _, d := range donations {
		userTotals[d.DiscordUserID] += d.Amount
	}

	entries := make([]DonationLeaderboardEntry, 0, len(userTotals))
	for userID, total := range userTotals {
		if total <= 0 {
			continue
		}

		user, err := s.session.User(userID)
		discordName := "Unknown User"
		if err == nil {
			discordName = user.Username
		}

		entries = append(entries, DonationLeaderboardEntry{
			DiscordID:   userID,
			DiscordName: discordName,
			TotalAmount: total,
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].TotalAmount != entries[j].TotalAmount {
			return entries[i].TotalAmount > entries[j].TotalAmount
		}
		return entries[i].DiscordName < entries[j].DiscordName
	})

	currentRank := 1
	for i := range entries {
		if i > 0 && entries[i].TotalAmount != entries[i-1].TotalAmount {
			currentRank = i + 1
		}
		entries[i].CurrentRank = currentRank
	}

	return entries, nil
}

// CreateOrUpdateLeaderboard posts the donation leaderboard, or edits the
// existing message if there is one.
func (s *DonationService) CreateOrUpdateLeaderboard(ctx context.Context, guildID string) error {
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
func (s *DonationService) UpdateLeaderboard(ctx context.Context, guildID string) error {
	return s.CreateOrUpdateLeaderboard(ctx, guildID)
}

func (s *DonationService) buildDonationLeaderboardEmbed(ctx context.Context, guildID string) (*discordgo.MessageEmbed, error) {
	entries, err := s.DonationLeaderboard(ctx, guildID)
	if err != nil {
		return nil, err
	}

	summary, err := s.FundsSummary(ctx, guildID)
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
