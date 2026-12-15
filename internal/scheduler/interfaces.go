package scheduler

import (
	"context"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
	"osrs-events/internal/services"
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

// EventService is the part of services.EventService the scheduler uses.
type EventService interface {
	CompleteEvent(ctx context.Context, event *database.Event) error
	CompleteEventWithoutSnapshotUpdate(ctx context.Context, event *database.Event) error
	StartNewEvent(ctx context.Context, guildID string, eventType database.EventType, startTime time.Time) (*services.StartEventResult, error)
	PrepareRolloverEvent(ctx context.Context, guildID string, eventType database.EventType, startTime time.Time) (*services.PreparedRolloverEvent, error)
	CommitRolloverEvent(ctx context.Context, prepared *services.PreparedRolloverEvent, statsByAccountID map[int64]*osrs.PlayerStats) error
}

// SnapshotService is the part of services.SnapshotService the scheduler uses.
type SnapshotService interface {
	UpdateSnapshotsForEvent(ctx context.Context, event *database.Event) ([]services.FailedAccountUpdate, error)
	UpdateSnapshotsForEvents(ctx context.Context, events []*database.Event) ([]services.FailedAccountUpdate, error)
	UpdateSnapshotsForEventsWithResult(ctx context.Context, events []*database.Event) (*services.UpdateSnapshotsForEventsResult, error)
	CreateInitialSnapshots(ctx context.Context, eventID int64, guildID, metricName string) (int, error)
	CalculateAndAwardPoints(ctx context.Context, event *database.Event) error
	ValidateRolloverCommitReadiness(ctx context.Context, expiringEvents []*database.Event, guildID string) error
}

// LeaderboardService redraws the BOTW and SOTW leaderboards; package discord
// implements it.
type LeaderboardService interface {
	UpdateWeeklyLeaderboard(ctx context.Context, guildID string, eventType database.EventType) error
	UpdateOverallLeaderboard(ctx context.Context, guildID string, eventType database.EventType) error
}

// InitializerService renames a guild's event categories; package discord
// implements it.
type InitializerService interface {
	RenameCategoryForEvent(ctx context.Context, guild *database.Guild, eventType database.EventType, event *database.Event) error
}
