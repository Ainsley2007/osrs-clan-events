package competition

import (
	"context"
	"errors"
	"fmt"

	"osrs-events/internal/database"
)

// ErrParticipantNotFound is returned when the user is not a participant in the guild.
var ErrParticipantNotFound = errors.New("participant not found")

// ParticipantService reads and updates participants.
type ParticipantService struct {
	store ParticipantStore
}

// NewParticipantService returns a ParticipantService.
func NewParticipantService(store ParticipantStore) *ParticipantService {
	return &ParticipantService{store: store}
}

// AddPoints adds (or subtracts) BOTW or SOTW points for a participant. The participant must already exist.
// eventType must be database.EventTypeBOTW or database.EventTypeSOTW. Returns ErrParticipantNotFound if the user has no participant row for the guild.
func (s *ParticipantService) AddPoints(ctx context.Context, guildID, discordUserID string, eventType database.EventType, amount int) error {
	if eventType != database.EventTypeBOTW && eventType != database.EventTypeSOTW {
		return fmt.Errorf("event type must be botw or sotw, got %q", eventType)
	}

	if _, err := s.store.Participant(ctx, discordUserID, guildID); err != nil {
		if errors.Is(err, database.ErrNotFound) {
			return ErrParticipantNotFound
		}
		return fmt.Errorf("look up participant: %w", err)
	}

	update := &database.ParticipantPointUpdate{
		DiscordUserID: discordUserID,
		GuildID:       guildID,
		BOTWPoints:    0,
		SOTWPoints:    0,
	}
	if eventType == database.EventTypeBOTW {
		update.BOTWPoints = amount
	} else {
		update.SOTWPoints = amount
	}
	return s.store.UpdateParticipantPoints(ctx, []*database.ParticipantPointUpdate{update})
}
