package database

import (
	"errors"
	"time"
)

var (
	// ErrNotFound is wrapped by single-row lookups when no row matches.
	// Callers should test for it with errors.Is.
	ErrNotFound               = errors.New("not found")
	ErrNoActiveEvent          = errors.New("no active event found")
	ErrPBSubmissionNotPending = errors.New("pb submission is not pending")
	ErrPBRecordNotFound       = errors.New("pb record not found")
	// ErrPBRecordNotImproved is returned when an approved time is not faster
	// than the PB already on record.
	ErrPBRecordNotImproved = errors.New("pb record not improved")
)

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

type Participant struct {
	DiscordUserID   string
	GuildID         string
	TotalPointsBOTW int
	TotalPointsSOTW int
}

type Account struct {
	ID            int64
	RSN           string
	DiscordUserID string
	ErrorCount    int
	IsActive      bool
}

type Event struct {
	ID            int64
	GuildID       string
	Type          string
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

type Snapshot struct {
	ID           int64
	EventID      int64
	AccountID    int64
	StartValue   int64
	CurrentValue int64
}

type SnapshotWithAccount struct {
	Snapshot *Snapshot
	Account  *Account
}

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
	Status                 string
	ReviewedByDiscordID    *string
	ReviewedAt             *time.Time
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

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

type PBLeaderboardMessage struct {
	GuildID   string
	GroupName string
	ChannelID string
	MessageID string
	UpdatedAt time.Time
}

type ParticipantPointUpdate struct {
	DiscordUserID string
	GuildID       string
	BOTWPoints    int
	SOTWPoints    int
}

type Donation struct {
	ID            int64
	GuildID       string
	DiscordUserID string
	Amount        int64
	CreatedAt     time.Time
	CreatedBy     string
}

type DonationSpending struct {
	ID          int64
	GuildID     string
	Amount      int64
	Description string
	CreatedAt   time.Time
	CreatedBy   string
}
