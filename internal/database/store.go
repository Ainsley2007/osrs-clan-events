package database

import (
	"context"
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
	BotwCategoryID         string
	BotwChannelID          string
	BotwOverallChannelID   string
	BotwMsgID              string
	BotwOverallMsgID       string
	SotwCategoryID         string
	SotwChannelID          string
	SotwOverallChannelID   string
	SotwMsgID              string
	SotwOverallMsgID       string
	PbCategoryID           string
	PbLeaderboardChannelID string
	PbProofsChannelID      string
	DonationChannelID      string
	DonationMsgID          string
	IntervalDay            string
	IntervalTime           string
}

type Participant struct {
	DiscordUserID   string
	GuildID         string
	TotalPointsBotw int
	TotalPointsSotw int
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
	MetricJsonID  string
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
	BotwPoints    int
	SotwPoints    int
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

type Store interface {
	SaveGuild(ctx context.Context, guild *Guild) error
	GetGuild(ctx context.Context, guildID string) (*Guild, error)
	DeleteGuild(ctx context.Context, guildID string) error
	ListGuildIDs(ctx context.Context) ([]string, error)
	PurgeOrphanedEvents(ctx context.Context) (int, error)

	SaveParticipant(ctx context.Context, p *Participant) error
	EnsureParticipant(ctx context.Context, discordUserID, guildID string) error
	GetParticipant(ctx context.Context, discordUserID, guildID string) (*Participant, error)
	GetParticipantsByGuild(ctx context.Context, guildID string) ([]*Participant, error)
	DeleteParticipant(ctx context.Context, discordUserID, guildID string) error

	SaveAccount(ctx context.Context, acc *Account) error
	GetAccount(ctx context.Context, id int64) (*Account, error)
	GetAccountsByDiscordID(ctx context.Context, discordUserID string) ([]*Account, error)
	CountActiveAccountsByDiscordID(ctx context.Context, discordUserID string) (int, error)
	GetAccountsByGuild(ctx context.Context, guildID string) ([]*Account, error)
	GetAccountByRSN(ctx context.Context, rsn, discordUserID string) (*Account, error)
	DeleteAccount(ctx context.Context, id int64) error
	UpdateAccountRSN(ctx context.Context, id int64, newRSN string) error
	GetActivePBCategories(ctx context.Context) ([]*PBCategory, error)
	GetPBCategoryBySlug(ctx context.Context, slug string) (*PBCategory, error)

	GetEvent(ctx context.Context, id int64) (*Event, error)
	GetActiveEvent(ctx context.Context, guildID string, eventType string) (*Event, error)
	GetActiveEvents(ctx context.Context, guildID string, eventType string) ([]*Event, error)
	GetAllEventsByGuildAndType(ctx context.Context, guildID string, eventType string) ([]*Event, error)
	CreateEvent(ctx context.Context, event *Event) error
	GetPendingStartEvents(ctx context.Context) ([]*Event, error)
	GetAllActiveEvents(ctx context.Context) ([]*Event, error)
	GetExpiredActiveEvents(ctx context.Context) ([]*Event, error)
	DeactivateEvent(ctx context.Context, eventID int64) error

	CreateSnapshot(ctx context.Context, snap *Snapshot) error
	GetSnapshot(ctx context.Context, eventID, accountID int64) (*Snapshot, error)
	GetSnapshotsByEvent(ctx context.Context, eventID int64) ([]*Snapshot, error)
	UpdateSnapshotCurrentValue(ctx context.Context, snapshotID int64, currentValue int64) error
	GetSnapshotsWithAccounts(ctx context.Context, eventID int64) ([]*SnapshotWithAccount, error)
	UpsertMissingAccountNotificationFailure(ctx context.Context, notification *MissingAccountNotification) error
	GetPendingMissingAccountNotifications(ctx context.Context) ([]*MissingAccountNotification, error)
	MarkMissingAccountNotificationDMSent(ctx context.Context, notificationID int64, sentAt time.Time) error
	ResolveMissingAccountNotification(ctx context.Context, accountID int64, guildID string, resolvedAt time.Time) error
	GetUnresolvedMissingAccountNotificationsByGuild(ctx context.Context, guildID string) ([]*MissingAccountNotification, error)
	ShouldSendMissingAccountWeeklySummary(ctx context.Context, guildID, weekKey string) (bool, error)
	MarkMissingAccountWeeklySummarySent(ctx context.Context, guildID, weekKey string, sentAt time.Time) error
	CreatePBSubmission(ctx context.Context, submission *PBSubmission) error
	UpdatePBSubmissionProofMessageID(ctx context.Context, submissionID int64, messageID string, updatedAt time.Time) error
	GetPendingPBSubmissionByProofMessageID(ctx context.Context, guildID, proofMessageID string) (*PBSubmission, error)
	ApprovePBSubmission(ctx context.Context, submissionID int64, reviewerDiscordID string, reviewedAt time.Time) error
	ApprovePBSubmissionWithRecord(ctx context.Context, submissionID int64, reviewerDiscordID string, reviewedAt time.Time, record *PBRecord) error
	UpdatePBSubmissionProofURL(ctx context.Context, submissionID int64, proofURL string, updatedAt time.Time) error
	RejectPBSubmission(ctx context.Context, submissionID int64, reviewerDiscordID string, reviewedAt time.Time) error
	UpsertPBRecordIfBetter(ctx context.Context, record *PBRecord) (bool, error)
	GetPBRecordByUserAndCategory(ctx context.Context, guildID, categorySlug, discordUserID string) (*PBRecord, error)
	GetPBRecordsByCategory(ctx context.Context, guildID, categorySlug string) ([]*PBRecord, error)
	GetPBGroupBundleMessage(ctx context.Context, guildID, groupName string) (*PBLeaderboardMessage, error)
	UpsertPBGroupBundleMessage(ctx context.Context, message *PBLeaderboardMessage) error
	ListPBGroupBundleMessagesByGuild(ctx context.Context, guildID string) ([]*PBLeaderboardMessage, error)
	DeletePBGroupBundleMessagesByGuild(ctx context.Context, guildID string) error

	UpdateParticipantPoints(ctx context.Context, updates []*ParticipantPointUpdate) error

	GetTotalGainedByParticipant(ctx context.Context, guildID, eventType string) (map[string]int64, error)

	SaveDonation(ctx context.Context, donation *Donation) error
	GetDonationsByGuild(ctx context.Context, guildID string) ([]*Donation, error)
	GetTotalDonatedByUser(ctx context.Context, guildID, discordUserID string) (int64, error)
	SaveDonationSpending(ctx context.Context, spending *DonationSpending) error
	GetTotalSpent(ctx context.Context, guildID string) (int64, error)
	UpdateDonationChannel(ctx context.Context, guildID, channelID string) error
	UpdateDonationMessageID(ctx context.Context, guildID, messageID string) error

	Close() error
}
