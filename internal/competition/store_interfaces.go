// Package competition holds the competition logic: linked accounts, BOTW and
// SOTW events and their rollover, the weekly vote, hiscore snapshots
// and points, and guild settings. It is shared by the Discord handlers and the
// scheduler and does not import Discord.
package competition

import (
	"context"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/firebase"
	"osrs-events/internal/osrs"
)

// AccountStore is the minimal persistence interface for account workflows.
type AccountStore interface {
	SaveAccount(ctx context.Context, acc *database.Account) error
	AccountByRSN(ctx context.Context, rsn, discordUserID string) (*database.Account, error)
	AccountsByDiscordID(ctx context.Context, discordUserID string) ([]*database.Account, error)
	DeleteAccount(ctx context.Context, id int64) error
	UpdateAccountRSN(ctx context.Context, id int64, newRSN string) error
	Participant(ctx context.Context, discordUserID, guildID string) (*database.Participant, error)
	EnsureParticipant(ctx context.Context, discordUserID, guildID string) error
	DeleteParticipant(ctx context.Context, discordUserID, guildID string) error
	ActiveEvent(ctx context.Context, guildID string, eventType database.EventType) (*database.Event, error)
}

// SnapshotStore is the minimal persistence interface for snapshot workflows.
type SnapshotStore interface {
	AccountsByGuild(ctx context.Context, guildID string) ([]*database.Account, error)
	Event(ctx context.Context, id int64) (*database.Event, error)
	CreateSnapshot(ctx context.Context, snap *database.Snapshot) error
	Snapshot(ctx context.Context, eventID, accountID int64) (*database.Snapshot, error)
	UpdateSnapshotCurrentValue(ctx context.Context, snapshotID int64, currentValue int64) error
	SnapshotsByEvent(ctx context.Context, eventID int64) ([]*database.Snapshot, error)
	Account(ctx context.Context, id int64) (*database.Account, error)
	SnapshotsWithAccounts(ctx context.Context, eventID int64) ([]*database.SnapshotWithAccount, error)
	UpdateParticipantPoints(ctx context.Context, updates []*database.ParticipantPointUpdate) error
	UnresolvedMissingAccountNotificationsByGuild(ctx context.Context, guildID string) ([]*database.MissingAccountNotification, error)
	SaveAccount(ctx context.Context, acc *database.Account) error
	ResolveMissingAccountNotification(ctx context.Context, accountID int64, guildID string, resolvedAt time.Time) error
}

// EventStore is the minimal persistence interface for event workflows.
type EventStore interface {
	ActiveEvent(ctx context.Context, guildID string, eventType database.EventType) (*database.Event, error)
	ActiveEvents(ctx context.Context, guildID string, eventType database.EventType) ([]*database.Event, error)
	AllEventsByGuildAndType(ctx context.Context, guildID string, eventType database.EventType) ([]*database.Event, error)
	CreateEvent(ctx context.Context, event *database.Event) error
	DeactivateEvent(ctx context.Context, eventID int64) error
	MetricPolls(ctx context.Context, guildID string, eventType database.EventType) ([]*database.MetricPoll, error)
	ForcedMetric(ctx context.Context, guildID string, eventType database.EventType) (*database.ForcedMetric, error)
}

// VoteStore is the minimal persistence interface for the weekly vote.
type VoteStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	ListGuildIDs(ctx context.Context) ([]string, error)
	ActiveEvent(ctx context.Context, guildID string, eventType database.EventType) (*database.Event, error)
	AllEventsByGuildAndType(ctx context.Context, guildID string, eventType database.EventType) ([]*database.Event, error)
	MetricScores(ctx context.Context, guildID string, eventType database.EventType) (map[string]int, error)
	MetricPolls(ctx context.Context, guildID string, eventType database.EventType) ([]*database.MetricPoll, error)
	UnresolvedMetricPolls(ctx context.Context) ([]*database.MetricPoll, error)
	CreateMetricPoll(ctx context.Context, poll *database.MetricPoll) error
	UpdateMetricPoll(ctx context.Context, poll *database.MetricPoll) error
	SaveForcedMetric(ctx context.Context, forced *database.ForcedMetric) error
}

// ParticipantStore is the minimal persistence interface for participant points workflows.
type ParticipantStore interface {
	Participant(ctx context.Context, discordUserID, guildID string) (*database.Participant, error)
	UpdateParticipantPoints(ctx context.Context, updates []*database.ParticipantPointUpdate) error
}

// GuildStore is the minimal persistence interface for guild workflows.
type GuildStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	SaveGuild(ctx context.Context, guild *database.Guild) error
	ListGuildIDs(ctx context.Context) ([]string, error)
	DeleteGuild(ctx context.Context, guildID string) error
	PurgeOrphanedEvents(ctx context.Context) (int, error)
}

// OSRSConfigProvider returns OSRS config (bosses/skills) from e.g. Firebase Remote Config. Selection logic lives in the event service.
type OSRSConfigProvider interface {
	FetchOSRSConfig(ctx context.Context) (*firebase.OSRSConfig, error)
}

// SnapshotManager abstracts snapshot operations used by EventService.
type SnapshotManager interface {
	CreateInitialSnapshotsWithResult(ctx context.Context, eventID int64, guildID, metricName string) (*InitialSnapshotResult, error)
	CreateInitialSnapshotsForEventsFromStats(ctx context.Context, events []*database.Event, statsByAccountID map[int64]*osrs.PlayerStats) error
	UpdateSnapshotsForEvent(ctx context.Context, event *database.Event) ([]FailedAccountUpdate, error)
	CalculateAndAwardPoints(ctx context.Context, event *database.Event) error
}
