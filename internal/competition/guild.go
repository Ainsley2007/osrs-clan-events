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
		return nil, fmt.Errorf("load guild %s: %w", guildID, err)
	}
	if err := s.store.CreateGuild(ctx, guildID); err != nil {
		return nil, fmt.Errorf("create guild: %w", err)
	}
	return s.store.Guild(ctx, guildID)
}

// UpdateLogChannel sets the channel the bot posts logs to.
func (s *GuildService) UpdateLogChannel(ctx context.Context, guildID, channelID string) error {
	if _, err := s.EnsureGuild(ctx, guildID); err != nil {
		return err
	}
	return s.store.SetLogChannel(ctx, guildID, channelID)
}
