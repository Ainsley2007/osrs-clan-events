// Package donation records clan bank donations and spending and computes
// the balance and donor ranking.
package donation

import (
	"context"
	"fmt"
	"sort"
	"time"

	"osrs-events/internal/database"
)

// Store is the storage Service needs.
type Store interface {
	SaveDonation(ctx context.Context, donation *database.Donation) error
	DonationsByGuild(ctx context.Context, guildID string) ([]*database.Donation, error)
	SaveDonationSpending(ctx context.Context, spending *database.DonationSpending) error
	TotalSpent(ctx context.Context, guildID string) (int64, error)
}

// Logger is the logging Service needs.
type Logger interface {
	Printf(format string, v ...any)
}

// Service records clan bank donations and spending and computes
// the balance and donor ranking.
type Service struct {
	store  Store
	names  UserNamer
	logger Logger
}

// UserNamer looks up a Discord user's name. Package discord implements it.
type UserNamer interface {
	UserName(discordUserID string) (string, error)
}

// NewService returns a Service.
func NewService(store Store, names UserNamer, logger Logger) *Service {
	return &Service{
		store:  store,
		names:  names,
		logger: logger,
	}
}

// LeaderboardEntry is one row of the donation leaderboard.
type LeaderboardEntry struct {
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
func (s *Service) AddDonation(ctx context.Context, guildID, userID string, amountGP int64, createdBy string) error {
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
func (s *Service) UseFunds(ctx context.Context, guildID string, amountGP int64, description string, createdBy string) error {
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
func (s *Service) FundsSummary(ctx context.Context, guildID string) (*FundsSummary, error) {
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
func (s *Service) DonationLeaderboard(ctx context.Context, guildID string) ([]LeaderboardEntry, error) {
	donations, err := s.store.DonationsByGuild(ctx, guildID)
	if err != nil {
		return nil, fmt.Errorf("get donations: %w", err)
	}

	userTotals := make(map[string]int64)
	for _, d := range donations {
		userTotals[d.DiscordUserID] += d.Amount
	}

	entries := make([]LeaderboardEntry, 0, len(userTotals))
	for userID, total := range userTotals {
		if total <= 0 {
			continue
		}

		discordName := "Unknown User"
		if name, err := s.names.UserName(userID); err == nil {
			discordName = name
		}

		entries = append(entries, LeaderboardEntry{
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

// formatAmountM formats gp in millions for messages, e.g. "1.5m".
func formatAmountM(gp int64) string {
	millions := float64(gp) / 1_000_000
	return fmt.Sprintf("%gm", millions)
}
