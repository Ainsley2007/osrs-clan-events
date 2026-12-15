package competition

import (
	"context"
	"errors"
	"fmt"

	"osrs-events/internal/database"
)

// GuildService reads and updates guild configuration.
type GuildService struct {
	store GuildStore
}

// NewGuildService returns a GuildService.
func NewGuildService(store GuildStore) *GuildService {
	return &GuildService{store: store}
}

// Guild returns a guild's configuration.
func (s *GuildService) Guild(ctx context.Context, guildID string) (*database.Guild, error) {
	return s.store.Guild(ctx, guildID)
}

// ListGuildIDs returns the IDs of all configured guilds.
func (s *GuildService) ListGuildIDs(ctx context.Context) ([]string, error) {
	return s.store.ListGuildIDs(ctx)
}

// DeleteGuild deletes a guild and all of its data.
func (s *GuildService) DeleteGuild(ctx context.Context, guildID string) error {
	return s.store.DeleteGuild(ctx, guildID)
}

// PurgeOrphanedEvents deletes data left by guilds that no longer exist.
func (s *GuildService) PurgeOrphanedEvents(ctx context.Context) (int, error) {
	return s.store.PurgeOrphanedEvents(ctx)
}

// EnsureGuild returns the guild's configuration, creating an empty one first
// if the guild has none.
func (s *GuildService) EnsureGuild(ctx context.Context, guildID string) (*database.Guild, error) {
	guild, err := s.store.Guild(ctx, guildID)
	if err == nil {
		return guild, nil
	}
	if !errors.Is(err, database.ErrNotFound) {
		// Saving a fresh guild here would wipe its channel settings.
		return nil, fmt.Errorf("load guild %s: %w", guildID, err)
	}
	guild = &database.Guild{
		GuildID:      guildID,
		IntervalDay:  "Sunday",
		IntervalTime: "22:00",
	}
	if err := s.store.SaveGuild(ctx, guild); err != nil {
		return nil, fmt.Errorf("create guild: %w", err)
	}
	return guild, nil
}

// UpdateLogChannel sets the channel the bot posts logs to.
func (s *GuildService) UpdateLogChannel(ctx context.Context, guildID, channelID string) error {
	guild, err := s.EnsureGuild(ctx, guildID)
	if err != nil {
		return err
	}

	guild.LogChannelID = channelID
	return s.store.SaveGuild(ctx, guild)
}

// UpdateDonationChannel sets the channel that shows the donation leaderboard.
func (s *GuildService) UpdateDonationChannel(ctx context.Context, guildID, channelID string) error {
	guild, err := s.EnsureGuild(ctx, guildID)
	if err != nil {
		return err
	}

	guild.DonationChannelID = channelID
	return s.store.SaveGuild(ctx, guild)
}
