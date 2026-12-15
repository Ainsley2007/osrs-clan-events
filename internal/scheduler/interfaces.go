package scheduler

import (
	"context"
	"time"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
)

// Store is the storage the scheduler needs.
type Store interface {
	ExpiredActiveEvents(ctx context.Context) ([]*database.Event, error)
	PendingStartEvents(ctx context.Context) ([]*database.Event, error)
	SnapshotsByEvent(ctx context.Context, eventID int64) ([]*database.Snapshot, error)
	AllActiveEvents(ctx context.Context) ([]*database.Event, error)
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	DeactivateEvent(ctx context.Context, eventID int64) error
	UpsertMissingAccountNotificationFailure(ctx context.Context, notification *database.MissingAccountNotification) error
	PendingMissingAccountNotifications(ctx context.Context) ([]*database.MissingAccountNotification, error)
	MarkMissingAccountNotificationDMSent(ctx context.Context, notificationID int64, sentAt time.Time) error
	ResolveMissingAccountNotification(ctx context.Context, accountID int64, guildID string, resolvedAt time.Time) error
	UnresolvedMissingAccountNotificationsByGuild(ctx context.Context, guildID string) ([]*database.MissingAccountNotification, error)
}

// Events is the part of competition.EventService the scheduler uses.
type Events interface {
	CompleteEvent(ctx context.Context, event *database.Event) error
	CompleteEventWithoutSnapshotUpdate(ctx context.Context, event *database.Event) error
	StartNewEvent(ctx context.Context, guildID string, eventType database.EventType, startTime time.Time) (*competition.StartEventResult, error)
	PrepareRolloverEvent(ctx context.Context, guildID string, eventType database.EventType, startTime time.Time) (*competition.PreparedRolloverEvent, error)
	CommitRolloverEvent(ctx context.Context, prepared *competition.PreparedRolloverEvent, statsByAccountID map[int64]*osrs.PlayerStats) error
}

// Snapshots is the part of competition.SnapshotService the scheduler uses.
type Snapshots interface {
	UpdateSnapshotsForEvent(ctx context.Context, event *database.Event) ([]competition.FailedAccountUpdate, error)
	UpdateSnapshotsForEvents(ctx context.Context, events []*database.Event) ([]competition.FailedAccountUpdate, error)
	UpdateSnapshotsForEventsWithResult(ctx context.Context, events []*database.Event) (*competition.UpdateSnapshotsForEventsResult, error)
	CreateInitialSnapshots(ctx context.Context, eventID int64, guildID, metricName string) (int, error)
	CalculateAndAwardPoints(ctx context.Context, event *database.Event) error
	ValidateRolloverCommitReadiness(ctx context.Context, expiringEvents []*database.Event, guildID string) error
}

// LeaderboardUpdater redraws the BOTW and SOTW leaderboards; package discord
// implements it.
type LeaderboardUpdater interface {
	UpdateWeeklyLeaderboard(ctx context.Context, guildID string, eventType database.EventType) error
	UpdateOverallLeaderboard(ctx context.Context, guildID string, eventType database.EventType) error
}

// CategoryRenamer renames a guild's event categories; package discord
// implements it.
type CategoryRenamer interface {
	RenameCategoryForEvent(ctx context.Context, guild *database.Guild, eventType database.EventType, event *database.Event) error
}
