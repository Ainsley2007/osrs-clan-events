package competition

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
	"osrs-events/internal/usererr"
)

// WeekChangeTimeout limits how long the week change and StartWeek may
// take to fetch the hiscores of every account.
const WeekChangeTimeout = 5 * time.Minute

// commitTimeout limits the database work after the fetch. It is not cut short
// by a shutdown, so it must stay well below the time a shutdown may take.
const commitTimeout = 30 * time.Second

// StartedWeek is what StartWeek started.
type StartedWeek struct {
	Events   []*database.Event // the Boss, the Skill or both, in that order
	NotFound []string          // RSNs without a start value, because the hiscores do not know them
}

// WeekRunningError is returned by StartWeek if the Boss and the Skill both run.
// One or both can be over, if the week change has not closed them yet.
type WeekRunningError struct {
	Events []*database.Event // the Boss and the Skill, in that order
}

func (e *WeekRunningError) Error() string {
	return "the Boss and the Skill of the Week are already running"
}

// ErrTooFewFound means that so many accounts are not on the hiscores that
// either their names are wrong or the hiscores have a problem.
var ErrTooFewFound error = usererr.Error("too few accounts were found on the hiscores")

// StartRefusedError is returned by StartWeek if it cannot start after the lookup.
type StartRefusedError struct {
	Err      error
	NotFound []string // RSNs that the hiscores do not know
}

func (e *StartRefusedError) Error() string { return e.Err.Error() }

func (e *StartRefusedError) Unwrap() error { return e.Err }

// StartWeek starts the Boss and the Skill of the Week, with a start value for
// every account that is on the hiscores. If one of them runs already, it starts
// only the other, until the same Sunday. If it returns an error, nothing was
// started. Cancelling ctx stops the fetch. It holds changing while it saves, so
// that this does not run into a week change.
func (s *EventService) StartWeek(ctx context.Context, guildID string, changing sync.Locker) (*StartedWeek, error) {
	fetch, cancel := context.WithTimeout(ctx, WeekChangeTimeout)
	defer cancel()
	running, err := s.runningEvents(fetch, guildID)
	if err != nil {
		return nil, err
	}
	var events []*database.Event
	if !hasType(running, database.EventTypeBOTW) {
		event, _, err := s.prepareBOTWEvent(fetch, guildID, clock.Now(), "")
		if err != nil {
			return nil, fmt.Errorf("pick a boss: %w", err)
		}
		events = append(events, event)
	}
	if !hasType(running, database.EventTypeSOTW) {
		event, _, err := s.prepareSOTWEvent(fetch, guildID, clock.Now(), "")
		if err != nil {
			return nil, fmt.Errorf("pick a skill: %w", err)
		}
		events = append(events, event)
	}
	if len(events) == 0 {
		return nil, &WeekRunningError{Events: running}
	}

	result, err := s.snapshotService.FetchStatsForNewEvents(fetch, guildID, events)
	refused := func(err error) error { return &StartRefusedError{Err: err, NotFound: notFoundRSNs(result)} }
	if err := FetchProblem(fetch, guildID, result, err); err != nil {
		return nil, refused(err)
	}

	changing.Lock()
	defer changing.Unlock()
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), commitTimeout)
	defer cancel()
	running, err = s.runningEvents(commit, guildID)
	if err != nil {
		return nil, refused(err)
	}
	events = slices.DeleteFunc(events, func(e *database.Event) bool { return hasType(running, e.Type) })
	if len(events) == 0 {
		return nil, &WeekRunningError{Events: running}
	}
	now := clock.Now() // the fetch may have passed the end of a week
	var starts []*database.EventWithSnapshots
	for _, event := range events {
		event.StartTime, event.EndTime, event.IsActive = now, nextWeekStart(now), true
		snapshots, err := s.snapshotService.InitialSnapshots(commit, event, result.FetchedStats)
		if err != nil {
			return nil, refused(err)
		}
		starts = append(starts, &database.EventWithSnapshots{Event: event, Snapshots: snapshots})
	}
	if err := s.store.CreateEventsWithSnapshots(commit, starts); err != nil {
		return nil, refused(fmt.Errorf("save the week: %w", err))
	}
	return &StartedWeek{Events: events, NotFound: notFoundRSNs(result)}, nil
}

func hasType(events []*database.Event, eventType database.EventType) bool {
	return slices.ContainsFunc(events, func(e *database.Event) bool { return e.Type == eventType })
}

// notFoundRSNs returns the accounts that are not on the hiscores, also those
// that were not looked up because they have been missing for days.
func notFoundRSNs(result *UpdateSnapshotsForEventsResult) []string {
	if result == nil {
		return nil
	}
	var rsns []string
	for _, f := range result.FailedUpdates {
		var notFound *osrs.PlayerNotFoundError
		if errors.As(f.Error, &notFound) {
			rsns = append(rsns, f.RSN)
		}
	}
	for _, p := range result.ParkedAccounts {
		rsns = append(rsns, p.RSN)
	}
	slices.Sort(rsns)
	return rsns
}

// runningEvents returns the guild's active Boss events, then its Skill events.
func (s *EventService) runningEvents(ctx context.Context, guildID string) ([]*database.Event, error) {
	botw, err := s.store.ActiveEvents(ctx, guildID, database.EventTypeBOTW)
	if err != nil {
		return nil, fmt.Errorf("get BOTW events: %w", err)
	}
	sotw, err := s.store.ActiveEvents(ctx, guildID, database.EventTypeSOTW)
	if err != nil {
		return nil, fmt.Errorf("get SOTW events: %w", err)
	}
	return slices.Concat(botw, sotw), nil
}

// FetchProblem tells in plain words why a fetch cannot be used to start a week.
// It returns nil if it can.
func FetchProblem(ctx context.Context, guildID string, result *UpdateSnapshotsForEventsResult, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return usererr.Error("the bot is restarting")
	}
	outOfTime := func(f FailedAccountUpdate) bool { return errors.Is(f.Error, osrs.ErrOutOfTime) }
	if ctx.Err() != nil || result != nil && slices.ContainsFunc(result.FailedUpdates, outOfTime) {
		return usererr.Error("it took too long to get every account from the hiscores")
	}
	if err != nil {
		return err
	}
	switch ClassifyFailuresByGuild(result)[guildID] {
	case FetchFailed:
		return usererr.Error("the hiscores gave no usable answer for " + failedAccounts(result.FailedUpdates))
	case FetchTooFewFound:
		return ErrTooFewFound
	}
	return nil
}

// failedAccounts names the accounts that failed for another reason than "not found".
func failedAccounts(failures []FailedAccountUpdate) string {
	const maxNames = 5
	seen := make(map[int64]bool)
	var names []string
	for _, f := range failures {
		var notFound *osrs.PlayerNotFoundError
		if seen[f.AccountID] || errors.As(f.Error, &notFound) {
			continue
		}
		seen[f.AccountID] = true
		reason := f.Reason()
		var netErr net.Error // its text has the web address
		if errors.As(f.Error, &netErr) {
			reason = "no answer"
		}
		names = append(names, fmt.Sprintf("`%s` (%s)", f.RSN, reason))
	}
	slices.Sort(names)
	if more := len(names) - maxNames; more > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:maxNames], ", "), more)
	}
	return strings.Join(names, ", ")
}
