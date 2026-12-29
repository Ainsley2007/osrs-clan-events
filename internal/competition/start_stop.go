package competition

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
)

// WeekChangeTimeout limits how long the week change, StartWeek and StopWeek
// may take to fetch the hiscores of every account.
const WeekChangeTimeout = 5 * time.Minute

// commitTimeout limits the database work after the fetch. It is not cut short
// by a shutdown, so it must stay well below the time a shutdown may take.
const commitTimeout = 30 * time.Second

// ErrNothingToStop is returned by StopWeek if no competition is running.
var ErrNothingToStop = errors.New("no active competitions to stop")

// StoppedEvent tells what StopWeek did with one competition.
type StoppedEvent struct {
	Event  *database.Event
	Payout WeekPayout
	Paid   bool  // whether Payout was reached
	Err    error // why the competition is not stopped
}

// String tells in plain words who got points and what went wrong.
func (e StoppedEvent) String() string {
	switch {
	case e.Err == nil:
		return e.Payout.String()
	case e.Paid:
		return fmt.Sprintf("%s, but it could not be stopped: %v", e.Payout, e.Err)
	}
	return fmt.Sprintf("not stopped and nothing paid: %v", e.Err)
}

// StartWeek starts a Boss and a Skill of the Week with a start value for every
// account that is on the hiscores. If it returns an error, nothing was started.
// Cancelling ctx stops the fetch.
func (s *EventService) StartWeek(ctx context.Context, guildID string) (botw, sotw *database.Event, err error) {
	fetch, cancel := context.WithTimeout(ctx, WeekChangeTimeout)
	defer cancel()
	if err := s.checkNothingRuns(fetch, guildID); err != nil {
		return nil, nil, err
	}
	botw, _, err = s.prepareBOTWEvent(fetch, guildID, clock.Now(), "")
	if err != nil {
		return nil, nil, fmt.Errorf("pick a boss: %w", err)
	}
	sotw, _, err = s.prepareSOTWEvent(fetch, guildID, clock.Now(), "")
	if err != nil {
		return nil, nil, fmt.Errorf("pick a skill: %w", err)
	}
	events := []*database.Event{botw, sotw}

	result, err := s.snapshotService.FetchStatsForNewEvents(fetch, guildID, events)
	if err := fetchProblem(fetch, guildID, result, err); err != nil {
		return nil, nil, err
	}
	if len(result.FetchedStats) == 0 {
		return nil, nil, errors.New("no participants found")
	}

	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), commitTimeout)
	defer cancel()
	if err := s.checkNothingRuns(commit, guildID); err != nil {
		return nil, nil, err
	}
	now := clock.Now() // the fetch may have passed the end of a week
	var starts []*database.EventWithSnapshots
	for _, event := range events {
		event.StartTime, event.EndTime, event.IsActive = now, nextWeekStart(now), true
		snapshots, err := s.snapshotService.InitialSnapshots(commit, event, result.FetchedStats)
		if err != nil {
			return nil, nil, err
		}
		starts = append(starts, &database.EventWithSnapshots{Event: event, Snapshots: snapshots})
	}
	if err := s.store.CreateEventsWithSnapshots(commit, starts); err != nil {
		return nil, nil, fmt.Errorf("save the competitions: %w", err)
	}
	return botw, sotw, nil
}

func (s *EventService) checkNothingRuns(ctx context.Context, guildID string) error {
	events, err := s.runningEvents(ctx, guildID)
	if err != nil {
		return err
	}
	if len(events) > 0 {
		return fmt.Errorf("%s: %w", strings.ToUpper(string(events[0].Type)), ErrEventAlreadyRunning)
	}
	return nil
}

// StopWeek fetches the final values of every running competition of the guild,
// then pays and ends them. If it returns an error, nothing was paid or ended.
// Cancelling ctx stops the fetch.
func (s *EventService) StopWeek(ctx context.Context, guildID string) ([]StoppedEvent, error) {
	fetch, cancel := context.WithTimeout(ctx, WeekChangeTimeout)
	defer cancel()
	events, err := s.runningEvents(fetch, guildID)
	if err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return nil, ErrNothingToStop
	}
	began := clock.Now()

	result, err := s.snapshotService.UpdateSnapshotsForEventsWithResult(fetch, events)
	if err := fetchProblem(fetch, guildID, result, err); err != nil {
		return nil, err
	}

	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), commitTimeout)
	defer cancel()
	running, err := s.runningEvents(commit, guildID)
	if err != nil {
		return nil, err
	}
	if !slices.EqualFunc(events, running, func(a, b *database.Event) bool { return a.ID == b.ID }) {
		return nil, errors.New("the competitions changed in the meantime")
	}
	now := clock.Now()
	if slices.ContainsFunc(events, func(e *database.Event) bool { return began.Before(e.EndTime) && !now.Before(e.EndTime) }) {
		return nil, errors.New("the week ended in the meantime, so the week change takes over")
	}
	var stopped []StoppedEvent
	for _, event := range events {
		stopped = append(stopped, s.endEvent(commit, event))
	}
	return stopped, nil
}

func (s *EventService) endEvent(ctx context.Context, event *database.Event) StoppedEvent {
	payout, err := s.points.PayWeek(ctx, event)
	if err != nil {
		return StoppedEvent{Event: event, Err: err}
	}
	return StoppedEvent{Event: event, Payout: payout, Paid: true, Err: s.store.DeactivateEvent(ctx, event.ID)}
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

// fetchProblem tells in plain words why a fetch cannot be used, by the same
// rule as the week change. It returns nil if it can.
func fetchProblem(ctx context.Context, guildID string, result *UpdateSnapshotsForEventsResult, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return errors.New("the bot is restarting")
	}
	outOfTime := func(f FailedAccountUpdate) bool { return errors.Is(f.Error, osrs.ErrOutOfTime) }
	if ctx.Err() != nil || result != nil && slices.ContainsFunc(result.FailedUpdates, outOfTime) {
		return errors.New("it took too long to get every account from the hiscores")
	}
	if err != nil {
		return err
	}
	if result.LoadError != nil {
		return fmt.Errorf("not every account could be loaded: %w", result.LoadError)
	}
	switch ClassifyFailuresByGuild(result)[guildID] {
	case FetchFailed:
		return errors.New("the hiscores gave no usable answer for " + failedAccounts(result.FailedUpdates))
	case FetchTooFewFound:
		return errors.New("too few accounts were found, so the hiscores probably have a problem")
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
		names = append(names, fmt.Sprintf("%s (%s)", f.RSN, f.Reason()))
	}
	slices.Sort(names)
	if more := len(names) - maxNames; more > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:maxNames], ", "), more)
	}
	return strings.Join(names, ", ")
}
