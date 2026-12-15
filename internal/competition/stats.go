package competition

import (
	"context"
	"fmt"
	"sort"

	"osrs-events/internal/database"
)

// StatsService builds a user's per-event history for the stats command.
type StatsService struct {
	store StatsStore
}

// StatsStore is the storage StatsService needs.
type StatsStore interface {
	AccountsByDiscordID(ctx context.Context, discordUserID string) ([]*database.Account, error)
	AllEventsByGuildAndType(ctx context.Context, guildID string, eventType database.EventType) ([]*database.Event, error)
	Snapshot(ctx context.Context, eventID, accountID int64) (*database.Snapshot, error)
}

// NewStatsService returns a StatsService.
func NewStatsService(store StatsStore) *StatsService {
	return &StatsService{
		store: store,
	}
}

// EventStats is a user's result in one event.
type EventStats struct {
	EventID      int64
	EventType    database.EventType
	WeekNumber   int
	MetricName   string
	AccountStats []AccountStat
	TotalGain    int64
	Points       int
}

// AccountStat is one account's gain in an event.
type AccountStat struct {
	RSN  string
	Gain int64
}

// UserEventStats returns the user's BOTW results and SOTW results.
func (s *StatsService) UserEventStats(ctx context.Context, discordUserID, guildID string) ([]EventStats, []EventStats, error) {
	accounts, err := s.store.AccountsByDiscordID(ctx, discordUserID)
	if err != nil || len(accounts) == 0 {
		return nil, nil, fmt.Errorf("no tracked accounts found")
	}

	botwEvents, err := s.store.AllEventsByGuildAndType(ctx, guildID, database.EventTypeBOTW)
	if err != nil {
		botwEvents = []*database.Event{}
	}

	sotwEvents, err := s.store.AllEventsByGuildAndType(ctx, guildID, database.EventTypeSOTW)
	if err != nil {
		sotwEvents = []*database.Event{}
	}

	botwStats := make([]EventStats, 0, len(botwEvents))
	for _, event := range botwEvents {
		stats := s.getEventStats(ctx, event, accounts)
		if len(stats) > 0 {
			totalGain := int64(0)
			for _, stat := range stats {
				totalGain += stat.Gain
			}
			points := s.calculatePoints(event, totalGain)

			botwStats = append(botwStats, EventStats{
				EventID:      event.ID,
				EventType:    event.Type,
				WeekNumber:   event.WeekNumber,
				MetricName:   event.MetricJSONID,
				AccountStats: stats,
				TotalGain:    totalGain,
				Points:       points,
			})
		}
	}

	sotwStats := make([]EventStats, 0, len(sotwEvents))
	for _, event := range sotwEvents {
		stats := s.getEventStats(ctx, event, accounts)
		if len(stats) > 0 {
			totalGain := int64(0)
			for _, stat := range stats {
				totalGain += stat.Gain
			}
			points := s.calculatePoints(event, totalGain)

			sotwStats = append(sotwStats, EventStats{
				EventID:      event.ID,
				EventType:    event.Type,
				WeekNumber:   event.WeekNumber,
				MetricName:   event.MetricJSONID,
				AccountStats: stats,
				TotalGain:    totalGain,
				Points:       points,
			})
		}
	}

	return botwStats, sotwStats, nil
}

func (s *StatsService) getEventStats(ctx context.Context, event *database.Event, accounts []*database.Account) []AccountStat {
	var stats []AccountStat

	for _, account := range accounts {
		snapshot, err := s.store.Snapshot(ctx, event.ID, account.ID)
		if err != nil {
			continue // No snapshot for this account
		}

		gain := snapshot.CurrentValue - snapshot.StartValue
		if gain > 0 {
			stats = append(stats, AccountStat{
				RSN:  account.RSN,
				Gain: gain,
			})
		}
	}

	sort.Slice(stats, func(i, j int) bool {
		return stats[i].Gain > stats[j].Gain
	})

	return stats
}

func (s *StatsService) calculatePoints(event *database.Event, totalGain int64) int {
	var threshold int64
	if event.Type == database.EventTypeBOTW {
		threshold = int64(event.ThresholdKC)
	} else {
		threshold = int64(event.XPThreshold)
	}

	if totalGain < threshold {
		return 0
	}

	var points int
	if event.Type == database.EventTypeBOTW {
		points = int(float64(totalGain) * event.PointsPerKC)
	} else {
		points = int(float64(totalGain) * event.PointsPerXP)
	}

	return points
}
