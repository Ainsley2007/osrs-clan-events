package scheduler

import (
	"context"
	"sync"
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
	ListGuildIDs(ctx context.Context) ([]string, error)
	AllEventsByGuildAndType(ctx context.Context, guildID string, eventType database.EventType) ([]*database.Event, error)
	DeactivateEvent(ctx context.Context, eventID int64) error
	UpsertMissingAccountNotificationFailure(ctx context.Context, notification *database.MissingAccountNotification) error
	PendingMissingAccountNotifications(ctx context.Context) ([]*database.MissingAccountNotification, error)
	MarkMissingAccountNotificationDMSent(ctx context.Context, notificationID int64, sentAt time.Time) error
	ResolveMissingAccountNotification(ctx context.Context, accountID int64, guildID string, resolvedAt time.Time) error
	UnresolvedMissingAccountNotificationsByGuild(ctx context.Context, guildID string) ([]*database.MissingAccountNotification, error)
}

// Events is the part of competition.EventService the scheduler uses.
type Events interface {
	PrepareRolloverEvent(ctx context.Context, guildID string, eventType database.EventType, startTime time.Time) (*competition.PreparedRolloverEvent, error)
	CommitRolloverEvent(ctx context.Context, prepared *competition.PreparedRolloverEvent, statsByAccountID map[int64]*osrs.PlayerStats) error
	StartWeek(ctx context.Context, guildID string, changing sync.Locker) (*competition.StartedWeek, error)
}

// Snapshots is the part of competition.SnapshotService the scheduler uses.
type Snapshots interface {
	UpdateSnapshotsForEventsWithResult(ctx context.Context, events []*database.Event) (*competition.UpdateSnapshotsForEventsResult, error)
	CreateInitialSnapshots(ctx context.Context, eventID int64, guildID, metricName string) (int, error)
	ValidateRolloverCommitReadiness(ctx context.Context, expiringEvents []*database.Event, guildID string) error
	DeactivateLongMissingAccounts(ctx context.Context, guildIDs []string, now time.Time) ([]competition.DeactivatedAccount, error)
}

// Points is the part of competition.PointsService the scheduler uses.
type Points interface {
	PayWeek(ctx context.Context, event *database.Event) (competition.WeekPayout, error)
	PaidWeek(ctx context.Context, event *database.Event) (competition.WeekPayout, error)
	SettleQuarters(ctx context.Context) (guildIDs []string, err error)
}

// Votes is the part of competition.VoteService the scheduler uses.
type Votes interface {
	OpenPolls(ctx context.Context, now time.Time) (postedIn []string)
	ClosePolls(ctx context.Context, now time.Time, wait time.Duration)
	RemoveUsedPolls(ctx context.Context, now time.Time)
}

// Publisher shows a guild's competitions on Discord; package discord
// implements it.
type Publisher interface {
	// Publish makes channels that are missing and updates the weekly post. An
	// error means that it is worth trying again soon.
	Publish(ctx context.Context, guildID string, startOrWeekChange bool) error
	// IsIn reports whether the bot is in a guild, as far as Discord told it.
	IsIn(guildID string) bool
}

// Problems tells the admins about problems and about weeks that start by
// themselves; package discord implements it.
type Problems interface {
	competition.ProblemLog
	// WeekStarted tells what started, and forgets that it did not before.
	WeekStarted(ctx context.Context, guildID string, started *competition.StartedWeek)
	// WeekNotStarted tells why nothing started, unless the admins know that.
	WeekNotStarted(ctx context.Context, guildID string, err error)
}

// Ranks gives members their rank; package discord implements it.
type Ranks interface {
	// Settle gives every member the rank of their points, without Discord.
	Settle(ctx context.Context) error
	// CheckAll makes the next Publish compare everybody in a guild with Discord.
	CheckAll(guildID string)
	// Due receives when a rank changed that Publish must show right away.
	Due() <-chan struct{}
	// Publish shows the ranks on Discord. It can take minutes. It returns the
	// guilds in which a next Publish still has new ranks to tell the admins.
	Publish(ctx context.Context) (unfinished []string)
}

// ProofReminder reminds admins of proofs that wait for review; package discord
// implements it.
type ProofReminder interface {
	Remind(ctx context.Context, guildID string)
}
