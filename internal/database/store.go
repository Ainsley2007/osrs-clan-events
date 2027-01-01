// Package database stores the bot's state in SQLite: guilds, accounts,
// events, snapshots, points, and PB submissions and records.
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

// PickedBy is how an event's boss or skill was chosen. Its values are stored
// in the events.picked_by column, so they must never change.
type PickedBy string

// Ways to choose a boss or skill. Events from before the weekly vote, and
// those of a week that the bot started outside a week change, have PickedByUnknown.
const (
	PickedByUnknown   PickedBy = ""
	PickedByAdmin     PickedBy = "admin"
	PickedByFavourite PickedBy = "favourite"
	PickedByRepeat    PickedBy = "repeat"
	PickedByMystery   PickedBy = "mystery"
	PickedByRandom    PickedBy = "random"
)

// MetricPollStatus is where a weekly poll is in its life. Its values are
// stored in the metric_polls.status column, so they must never change.
type MetricPollStatus string

// Metric poll statuses.
const (
	MetricPollDraft  MetricPollStatus = "draft"  // options are fixed, message not confirmed yet
	MetricPollOpen   MetricPollStatus = "open"   // message posted, final votes not read yet
	MetricPollClosed MetricPollStatus = "closed" // final votes stored
	MetricPollFailed MetricPollStatus = "failed" // never posted, or its votes can't be read
)

// PointSource is what a member got points for. Its values are stored in the
// point_payouts.source column, so they must never change.
type PointSource string

// Point sources.
const (
	PointSourceBOTWMinimum PointSource = "botw_minimum"
	PointSourceBOTWTop3    PointSource = "botw_top3"
	PointSourceSOTWMinimum PointSource = "sotw_minimum"
	PointSourceSOTWTop3    PointSource = "sotw_top3"
	PointSourceQuarterTop3 PointSource = "quarter_top3"
	PointSourceCorrection  PointSource = "correction"
	PointSourcePB          PointSource = "pb"
	PointSourceSplit       PointSource = "split"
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

// Guild holds a Discord server's bot configuration: the channels and categories
// the bot manages, and the weekly rollover schedule. The BOTW and SOTW channels
// and the three old categories are from before the one category of the bot; it
// removes them and empties their fields.
type Guild struct {
	GuildID                string
	LogChannelID           string
	EventsCategoryID       string
	EventsChannelID        string
	VoteChannelID          string
	VoteOpen               bool // members can vote in the vote channel now
	BOTWCategoryID         string
	BOTWChannelID          string
	BOTWOverallChannelID   string
	SOTWCategoryID         string
	SOTWChannelID          string
	SOTWOverallChannelID   string
	PBCategoryID           string
	PBLeaderboardChannelID string
	PBProofsChannelID      string
	IntervalDay            string
	IntervalTime           string
}

// Participant is someone who is in the server of a guild and is not a bot. The
// row goes when they leave; what else is stored about them stays. The totals are
// from before point payouts were stored and no longer change.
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
	PickedBy      PickedBy
}

// MetricPoll is the weekly vote for the next boss or skill. MysteryMetric
// must stay hidden until the new week starts.
type MetricPoll struct {
	ID              int64
	GuildID         string
	Type            EventType
	ClosesAt        time.Time
	ChannelID       string
	MessageID       string
	Status          MetricPollStatus
	FavouriteMetric string // empty when the poll has no Crowd Favourite option
	RepeatMetric    string
	MysteryMetric   string
	FavouriteVotes  int
	RepeatVotes     int
	MysteryVotes    int
	MessageRemoved  bool // also if the bot gave up on removing it
}

// WeeklyPost is the message in the events channel about one week. It is
// Finished once it shows the end result.
type WeeklyPost struct {
	GuildID   string
	WeekStart time.Time // Sunday 00:00 UTC
	ChannelID string
	MessageID string
	Finished  bool
}

// ForcedMetric is an admin's pick for the week that starts at WeekStart.
type ForcedMetric struct {
	GuildID      string
	Type         EventType
	WeekStart    time.Time
	MetricJSONID string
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

// EventWithSnapshots is a new event with the snapshots it starts with.
type EventWithSnapshots struct {
	Event     *Event
	Snapshots []*Snapshot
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
	Teammates              []ProofMember // empty for a submission from before they were stored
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

// PointPayout is one row of points given to a member. A member's total and the
// leaderboard of a quarter are the sums of these rows.
type PointPayout struct {
	GuildID       string
	DiscordUserID string
	Source        PointSource
	Amount        int
	Quarter       string // such as "2027-Q1"
	// OnceKey is what the source pays only once per member, such as the first
	// day of a week. Empty if the source can pay any number of times.
	OnceKey string
	Reason  string
	PaidAt  time.Time
}

// SystemReviewerID is stored as the reviewer when the bot itself closes a PB
// submission or a split that could not be sent in completely.
const SystemReviewerID = "system"

// ProofMember is someone who took part in a PB or sent in a drop split, with the name
// they had when it was sent in.
type ProofMember struct {
	DiscordUserID string
	DisplayName   string
}

// Split is a drop whose value was shared in the clan. It has the statuses of a PB
// submission.
type Split struct {
	ID             int64
	GuildID        string
	DropName       string // may be empty
	Value          int64
	Member         ProofMember // who sent it in
	ProofURL       string
	ProofMessageID string
	Status         PBSubmissionStatus
	ReviewedBy     string // empty as long as it waits
	CreatedAt      time.Time
}

// Award is what the members of an approved PB or drop split earn.
type Award struct {
	Source       PointSource
	SubmissionID int64
	CategorySlug string // of a PB: a member gets at most Points for it per quarter
	Points       int    // per member
	Members      []ProofMember
	Absent       []string // user IDs of members who left the server; they get nothing
	Reason       string
	PaidAt       time.Time
	Quarter      string // such as "2027-Q1"
	RankOf       func(points int) int
}

// MemberAward is what one member got from an Award, and why it was less.
type MemberAward struct {
	ProofMember
	Points     int
	InServer   bool
	PaidBefore int // for the same category in the same quarter
}

// AwardResult is what an Award paid.
type AwardResult struct {
	Members     []MemberAward
	RankChanged bool
}

// RankRole is the Discord role that the bot made for a rank. RoleID is empty as
// long as the bot does not know that the role exists.
type RankRole struct {
	GuildID   string
	Rank      int
	RoleID    string
	Name      string // what the bot set last, or will set on a role that it makes
	PictureID string // of the icon that the bot set last; empty without an icon
	Color     int    // what the bot set last; 0 if it never set one
}

// RoleRankUnknown is the MemberRank.RoleRank while the bot changes the roles.
const RoleRankUnknown = -1

// MemberRank is the rank of a member. It stays stored when they leave the server.
type MemberRank struct {
	GuildID       string
	DiscordUserID string
	Rank          int
	ToldRank      int // the rank that the admins know of
	RoleRank      int // the rank whose role the member has, 0 before the first check, or RoleRankUnknown
	// The post about a change that may be on Discord already; PostKey is empty
	// if there is none. Members who are in one post have the same key.
	PostKey       string
	PostRank      int
	PostChannelID string
	PostAfter     string // the ID of the post is higher than this
}

// QuarterBonus is what a member of the top 3 of a quarter got.
type QuarterBonus struct {
	DiscordUserID string
	Bonus         int
	Points        int // of the quarter, without the bonus
}

// GuildQuarter is a quarter in a guild.
type GuildQuarter struct {
	GuildID string
	Quarter string
}

// QuarterScore is a member's result in one quarter.
type QuarterScore struct {
	DiscordUserID string
	Points        int
	JoinedWeeks   int
}
