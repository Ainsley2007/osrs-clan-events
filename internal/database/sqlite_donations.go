package database

import (
	"context"
	"fmt"
)

// SaveDonation inserts a donation and sets its ID.
func (s *SQLiteStore) SaveDonation(ctx context.Context, donation *Donation) error {
	query := `INSERT INTO donations (guild_id, discord_user_id, amount, created_at, created_by)
		VALUES (?, ?, ?, ?, ?)`

	result, err := s.db.ExecContext(ctx, query,
		donation.GuildID, donation.DiscordUserID, donation.Amount, donation.CreatedAt, donation.CreatedBy,
	)
	if err != nil {
		return fmt.Errorf("save donation: %w", err)
	}

	id, err := result.LastInsertId()
	if err != nil {
		return fmt.Errorf("get donation ID: %w", err)
	}

	donation.ID = id
	return nil
}

// DonationsByGuild returns a guild's donations.
func (s *SQLiteStore) DonationsByGuild(ctx context.Context, guildID string) ([]*Donation, error) {
	query := `SELECT id, guild_id, discord_user_id, amount, created_at, created_by
		FROM donations WHERE guild_id = ? ORDER BY created_at DESC`

	rows, err := s.db.QueryContext(ctx, query, guildID)
	if err != nil {
		return nil, fmt.Errorf("query donations: %w", err)
	}
	defer rows.Close()

	var donations []*Donation
	for rows.Next() {
		var d Donation
		err := rows.Scan(&d.ID, &d.GuildID, &d.DiscordUserID, &d.Amount, &d.CreatedAt, &d.CreatedBy)
		if err != nil {
			return nil, fmt.Errorf("scan donation: %w", err)
		}
		donations = append(donations, &d)
	}

	return donations, rows.Err()
}

// TotalDonatedByUser returns the sum of a user's donations in a guild.
func (s *SQLiteStore) TotalDonatedByUser(ctx context.Context, guildID, discordUserID string) (int64, error) {
	query := `SELECT COALESCE(SUM(amount), 0) FROM donations WHERE guild_id = ? AND discord_user_id = ?`

	var total int64
	err := s.db.QueryRowContext(ctx, query, guildID, discordUserID).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("get total donated: %w", err)
	}

	return total, nil
}

// SaveDonationSpending inserts a spending entry and sets its ID.
func (s *SQLiteStore) SaveDonationSpending(ctx context.Context, spending *DonationSpending) error {
	query := `INSERT INTO donation_spending (guild_id, amount, description, created_at, created_by)
		VALUES (?, ?, ?, ?, ?)`

	result, err := s.db.ExecContext(ctx, query,
		spending.GuildID, spending.Amount, spending.Description, spending.CreatedAt, spending.CreatedBy,
	)
	if err != nil {
		return fmt.Errorf("save donation spending: %w", err)
	}

	id, err := result.LastInsertId()
	if err != nil {
		return fmt.Errorf("get spending ID: %w", err)
	}

	spending.ID = id
	return nil
}

// TotalSpent returns the sum of a guild's spending entries.
func (s *SQLiteStore) TotalSpent(ctx context.Context, guildID string) (int64, error) {
	query := `SELECT COALESCE(SUM(amount), 0) FROM donation_spending WHERE guild_id = ?`

	var total int64
	err := s.db.QueryRowContext(ctx, query, guildID).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("get total spent: %w", err)
	}

	return total, nil
}

// UpdateDonationChannel sets the channel that shows the donation leaderboard.
func (s *SQLiteStore) UpdateDonationChannel(ctx context.Context, guildID, channelID string) error {
	guild, err := s.Guild(ctx, guildID)
	if err != nil {
		return fmt.Errorf("get guild: %w", err)
	}

	guild.DonationChannelID = channelID
	return s.SaveGuild(ctx, guild)
}

// UpdateDonationMessageID sets the message that shows the donation leaderboard.
func (s *SQLiteStore) UpdateDonationMessageID(ctx context.Context, guildID, messageID string) error {
	guild, err := s.Guild(ctx, guildID)
	if err != nil {
		return fmt.Errorf("get guild: %w", err)
	}

	guild.DonationMsgID = messageID
	return s.SaveGuild(ctx, guild)
}
