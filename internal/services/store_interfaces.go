// Package services holds the bot's business logic: accounts, events and
// rollover, snapshots and points, leaderboards, PBs and donations. It is
// shared by the Discord handlers and the scheduler.
package services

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
}

// EventStore is the minimal persistence interface for event workflows.
type EventStore interface {
	ActiveEvent(ctx context.Context, guildID string, eventType database.EventType) (*database.Event, error)
	ActiveEvents(ctx context.Context, guildID string, eventType database.EventType) ([]*database.Event, error)
	AllEventsByGuildAndType(ctx context.Context, guildID string, eventType database.EventType) ([]*database.Event, error)
	CreateEvent(ctx context.Context, event *database.Event) error
	DeactivateEvent(ctx context.Context, eventID int64) error
}

// ParticipantStore is the minimal persistence interface for participant points workflows.
type ParticipantStore interface {
	Participant(ctx context.Context, discordUserID, guildID string) (*database.Participant, error)
	UpdateParticipantPoints(ctx context.Context, updates []*database.ParticipantPointUpdate) error
}

// LeaderboardStore is the minimal persistence interface for leaderboard workflows.
type LeaderboardStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	ActiveEvent(ctx context.Context, guildID string, eventType database.EventType) (*database.Event, error)
	SnapshotsWithAccounts(ctx context.Context, eventID int64) ([]*database.SnapshotWithAccount, error)
	AccountsByGuild(ctx context.Context, guildID string) ([]*database.Account, error)
	CountActiveAccountsByDiscordID(ctx context.Context, discordUserID string) (int, error)
	Participant(ctx context.Context, discordUserID, guildID string) (*database.Participant, error)
	ParticipantsByGuild(ctx context.Context, guildID string) ([]*database.Participant, error)
	TotalGainedByParticipant(ctx context.Context, guildID string, eventType database.EventType) (map[string]int64, error)
}

// GuildStore is the minimal persistence interface for guild workflows.
type GuildStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	SaveGuild(ctx context.Context, guild *database.Guild) error
	ListGuildIDs(ctx context.Context) ([]string, error)
	DeleteGuild(ctx context.Context, guildID string) error
	PurgeOrphanedEvents(ctx context.Context) (int, error)
}

// InitializerStore is the minimal persistence interface for guild initialization.
type InitializerStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	SaveGuild(ctx context.Context, guild *database.Guild) error
	ActiveEvent(ctx context.Context, guildID string, eventType database.EventType) (*database.Event, error)
	ActivePBCategories(ctx context.Context) ([]*database.PBCategory, error)
	ListPBGroupBundleMessagesByGuild(ctx context.Context, guildID string) ([]*database.PBLeaderboardMessage, error)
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

// DonationStore is the minimal persistence interface for donation workflows.
type DonationStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	SaveDonation(ctx context.Context, donation *database.Donation) error
	DonationsByGuild(ctx context.Context, guildID string) ([]*database.Donation, error)
	TotalDonatedByUser(ctx context.Context, guildID, discordUserID string) (int64, error)
	SaveDonationSpending(ctx context.Context, spending *database.DonationSpending) error
	TotalSpent(ctx context.Context, guildID string) (int64, error)
	UpdateDonationMessageID(ctx context.Context, guildID, messageID string) error
}

// PBStore is the storage PBService needs.
type PBStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	ActivePBCategories(ctx context.Context) ([]*database.PBCategory, error)
	PBCategoryBySlug(ctx context.Context, slug string) (*database.PBCategory, error)
	CreatePBSubmission(ctx context.Context, submission *database.PBSubmission) error
	UpdatePBSubmissionProofMessageID(ctx context.Context, submissionID int64, messageID string, updatedAt time.Time) error
	PendingPBSubmissionByProofMessageID(ctx context.Context, guildID, proofMessageID string) (*database.PBSubmission, error)
	ApprovePBSubmissionWithRecord(ctx context.Context, submissionID int64, reviewerDiscordID string, reviewedAt time.Time, record *database.PBRecord) error
	UpdatePBSubmissionProofURL(ctx context.Context, submissionID int64, proofURL string, updatedAt time.Time) error
	RejectPBSubmission(ctx context.Context, submissionID int64, reviewerDiscordID string, reviewedAt time.Time) error
	PBRecordByUserAndCategory(ctx context.Context, guildID, categorySlug, discordUserID string) (*database.PBRecord, error)
	PBRecordsByCategory(ctx context.Context, guildID, categorySlug string) ([]*database.PBRecord, error)
	PBGroupBundleMessage(ctx context.Context, guildID, groupName string) (*database.PBLeaderboardMessage, error)
	UpsertPBGroupBundleMessage(ctx context.Context, message *database.PBLeaderboardMessage) error
	ListPBGroupBundleMessagesByGuild(ctx context.Context, guildID string) ([]*database.PBLeaderboardMessage, error)
	DeletePBGroupBundleMessagesByGuild(ctx context.Context, guildID string) error
}
