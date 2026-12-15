// Package database stores the bot's state in SQLite: guilds, accounts,
// events, snapshots, points, PB submissions and records, and donations.
//
// The package uses the "sqlite" database/sql driver but does not register
// it. Programs must link one in, normally with
//
//	import _ "modernc.org/sqlite"
//
// in package main.
package database

import (
	"errors"
	"time"
)

var (
	// ErrNotFound is wrapped by single-row lookups when no row matches.
	// Callers should test for it with errors.Is.
	ErrNotFound = errors.New("not found")
	// ErrNoActiveEvent is returned by ActiveEvent when the guild has no running event of that type.
	ErrNoActiveEvent = errors.New("no active event found")
	// ErrPBSubmissionNotPending is returned when a submission was already approved or rejected.
	ErrPBSubmissionNotPending = errors.New("pb submission is not pending")
	// ErrPBRecordNotFound is returned when a user has no PB on record for a category.
	ErrPBRecordNotFound = errors.New("pb record not found")
	// ErrPBRecordNotImproved is returned when an approved time is not faster
	// than the PB already on record.
	ErrPBRecordNotImproved = errors.New("pb record not improved")
)

// EventType is the kind of weekly competition. Its values are stored in
// the events.type column, so they must never change.
type EventType string

// Event types.
const (
	EventTypeBOTW EventType = "botw" // Boss of the Week
	EventTypeSOTW EventType = "sotw" // Skill of the Week
)

// PBSubmissionStatus is where a PB submission is in review. Its values are
// stored in the pb_submissions.status column, so they must never change.
type PBSubmissionStatus string

// PB submission statuses.
const (
	PBSubmissionPending  PBSubmissionStatus = "pending"
	PBSubmissionAccepted PBSubmissionStatus = "accepted"
	PBSubmissionRejected PBSubmissionStatus = "rejected"
)

// Guild holds a Discord server's bot configuration: the channels, categories and
// messages the bot manages, and the weekly rollover schedule.
type Guild struct {
	GuildID                string
	LogChannelID           string
	BOTWCategoryID         string
	BOTWChannelID          string
	BOTWOverallChannelID   string
	BOTWMsgID              string
	BOTWOverallMsgID       string
	SOTWCategoryID         string
	SOTWChannelID          string
	SOTWOverallChannelID   string
	SOTWMsgID              string
	SOTWOverallMsgID       string
	PBCategoryID           string
	PBLeaderboardChannelID string
	PBProofsChannelID      string
	DonationChannelID      string
	DonationMsgID          string
	IntervalDay            string
	IntervalTime           string
}

// Participant is a Discord member's running BOTW and SOTW point totals in one guild.
type Participant struct {
	DiscordUserID   string
	GuildID         string
	TotalPointsBOTW int
	TotalPointsSOTW int
}

// Account is an OSRS character (RSN) linked to a Discord user. ErrorCount
// counts consecutive failed hiscore lookups.
type Account struct {
	ID            int64
	RSN           string
	DiscordUserID string
	ErrorCount    int
	IsActive      bool
}

// Event is one weekly BOTW or SOTW competition in a guild.
type Event struct {
	ID            int64
	GuildID       string
	Type          EventType
	WeekNumber    int
	MetricJSONID  string
	BossesToTrack string
	StartTime     time.Time
	EndTime       time.Time
	IsActive      bool
	PointsPerKC   float64
	PointsPerXP   float64
	ThresholdKC   int
	XPThreshold   int
}

// Snapshot records an account's KC or XP at the start of an event and its
// latest value, so gains are CurrentValue - StartValue.
type Snapshot struct {
	ID           int64
	EventID      int64
	AccountID    int64
	StartValue   int64
	CurrentValue int64
}

// SnapshotWithAccount pairs a snapshot with the account it belongs to.
type SnapshotWithAccount struct {
	Snapshot *Snapshot
	Account  *Account
}

// MissingAccountNotification tracks an account whose hiscore lookups keep
// failing, and whether its owner has been sent a DM about it.
type MissingAccountNotification struct {
	ID            int64
	AccountID     int64
	DiscordUserID string
	GuildID       string
	RSN           string
	FirstFailedAt time.Time
	LastFailedAt  time.Time
	DMSentAt      *time.Time
	ResolvedAt    *time.Time
}

// PBCategory is a boss or activity that PBs can be submitted for. Categories
// are seeded in seedPBCategories and grouped into leaderboard groups.
type PBCategory struct {
	ID            int64
	Slug          string
	DisplayName   string
	GroupName     string
	GroupOrder    int
	DisplayOrder  int
	IsActive      bool
	EmbedImageURL string
}

// PBSubmission is a PB time waiting for, or past, moderator review.
type PBSubmission struct {
	ID                     int64
	GuildID                string
	CategorySlug           string
	DiscordUserID          string
	DisplayName            string
	LeaderboardDisplayName string
	TimeText               *string
	TimeCentiseconds       *int64
	ProofURL               string
	ProofMessageID         *string
	Status                 PBSubmissionStatus
	ReviewedByDiscordID    *string
	ReviewedAt             *time.Time
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

// PBRecord is a user's approved best time in one PB category.
type PBRecord struct {
	ID                int64
	GuildID           string
	CategorySlug      string
	DiscordUserID     string
	DisplayName       string
	TimeText          string
	TimeCentiseconds  int64
	ProofSubmissionID int64
	ProofURL          string
	UpdatedAt         time.Time
	CreatedAt         time.Time
}

// PBLeaderboardMessage locates the Discord message that shows a leaderboard group.
type PBLeaderboardMessage struct {
	GuildID   string
	GroupName string
	ChannelID string
	MessageID string
	UpdatedAt time.Time
}

// ParticipantPointUpdate is a points delta to add to a participant's totals.
type ParticipantPointUpdate struct {
	DiscordUserID string
	GuildID       string
	BOTWPoints    int
	SOTWPoints    int
}

// Donation is an amount a member donated to the clan bank.
type Donation struct {
	ID            int64
	GuildID       string
	DiscordUserID string
	Amount        int64
	CreatedAt     time.Time
	CreatedBy     string
}

// DonationSpending is an amount spent from the clan bank.
type DonationSpending struct {
	ID          int64
	GuildID     string
	Amount      int64
	Description string
	CreatedAt   time.Time
	CreatedBy   string
}
