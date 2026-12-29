package scheduler

import (
	"errors"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
)

// RolloverEvent summarizes a competition that completed or started during rollover.
type RolloverEvent struct {
	EventType  database.EventType
	MetricName string
	WeekNumber int
	Payout     competition.WeekPayout // of a completed competition
	PickedBy   database.PickedBy      // how a started competition's metric was chosen
	PickNote   string                 // for admins: why it is not the voted or forced one
}

// ErrDMUnreachable is wrapped by Notifier.SendAccountNotFoundDM when the user
// can't be messaged at all (no shared server, or DMs closed), so retrying is
// pointless.
var ErrDMUnreachable = errors.New("user can't receive DMs from the bot")

// Notifier sends user-facing Discord messages triggered by background jobs.
type Notifier interface {
	SendRolloverCompleteLog(channelID string, completed, new []RolloverEvent, unresolvedRSNs []string)
	SendAccountNotFoundDM(discordUserID, guildID, rsn string) error
}

type noopNotifier struct{}

func (noopNotifier) SendRolloverCompleteLog(string, []RolloverEvent, []RolloverEvent, []string) {}
func (noopNotifier) SendAccountNotFoundDM(string, string, string) error                         { return nil }
