package scheduler

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
)

// fakePolls is a Discord where polls are final as soon as votes has their
// counts, keyed by message ID.
type fakePolls struct {
	posted  []string // questions
	ended   int
	votes   map[string][]int
	removed []string // message IDs
}

func (f *fakePolls) PostPoll(_ context.Context, _, question string, _ []string, _ int) (string, error) {
	f.posted = append(f.posted, question)
	return fmt.Sprintf("poll%d", len(f.posted)), nil
}
func (f *fakePolls) FindPoll(context.Context, string, string, []string) (string, error) {
	return "", nil
}
func (f *fakePolls) Poll(_ context.Context, _, messageID string) (*competition.PollState, error) {
	votes, ok := f.votes[messageID]
	return &competition.PollState{Final: ok, Votes: votes}, nil
}
func (f *fakePolls) EndPoll(context.Context, string, string) error { f.ended++; return nil }
func (f *fakePolls) RemovePoll(_ context.Context, _, messageID string) (bool, error) {
	f.removed = append(f.removed, messageID)
	return true, nil
}

func (f *fakePolls) IsVisible(context.Context, string) (bool, error) { return false, nil }

// lastSunday returns the most recent Sunday 00:00 UTC.
func lastSunday() time.Time {
	now := time.Now().UTC()
	return time.Date(now.Year(), now.Month(), now.Day()-int(now.Weekday()), 0, 0, 0, 0, time.UTC)
}

// newVoteE2E is newE2E with a week that ended last Sunday and its poll posted at openedAt.
func newVoteE2E(t *testing.T, start, openedAt time.Time) *e2e {
	t.Helper()
	e, acc := newE2E(t, fakeHiscores{"Active": 170}, "Active")
	if err := e.store.SaveGuild(t.Context(), &database.Guild{GuildID: "g1", LogChannelID: "logs", VoteChannelID: "vote"}); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}
	old := e.createEvent(t, start, lastSunday())
	e.snapshot(t, old.ID, acc["Active"].ID, 100, 100)
	e.votes.OpenPolls(t.Context(), openedAt)
	if len(e.polls.posted) != 1 {
		t.Fatalf("posted polls = %q, want one boss poll", e.polls.posted)
	}
	return e
}

func (e *e2e) activeBOTW(t *testing.T) *database.Event {
	t.Helper()
	event, err := e.store.ActiveEvent(t.Context(), "g1", database.EventTypeBOTW)
	if err != nil {
		t.Fatalf("ActiveEvent: %v", err)
	}
	return event
}

func TestRolloverUsesPollResultOnce(t *testing.T) {
	sunday := lastSunday()
	e := newVoteE2E(t, sunday.AddDate(0, 0, -7), sunday.Add(-48*time.Hour))
	e.polls.votes["poll1"] = []int{3, 1} // run it back, mystery

	e.s.processEventCompletions(t.Context())
	e.s.processEventCompletions(t.Context())

	got := e.activeBOTW(t)
	if got.PickedBy != database.PickedByRepeat || got.WeekNumber != 2 {
		t.Errorf("new event = picked by %q, week %d, want repeat, week 2", got.PickedBy, got.WeekNumber)
	}
	if !got.StartTime.Equal(sunday) || !got.EndTime.Equal(sunday.AddDate(0, 0, 7)) {
		t.Errorf("new event runs %v to %v, want one week from %v", got.StartTime, got.EndTime, sunday)
	}
	scores, err := e.store.MetricScores(t.Context(), "g1", database.EventTypeBOTW)
	if err != nil {
		t.Fatalf("MetricScores: %v", err)
	}
	if scores["vorkath"] != 4 { // 3 votes + 1 member over the minimum
		t.Errorf("Vorkath score = %d, want 4", scores["vorkath"])
	}
	e.s.publishChanges(t.Context())
	if n := len(e.discord.rolloverLogs); n != 1 {
		t.Errorf("rollover logs = %d, want 1", n)
	}
}

func TestRolloverWithUnreadablePollDrawsAtRandom(t *testing.T) {
	sunday := lastSunday()
	e := newVoteE2E(t, sunday.AddDate(0, 0, -7), sunday.Add(-48*time.Hour))

	e.s.processEventCompletions(t.Context()) // Discord never finalizes the poll

	if got := e.activeBOTW(t).PickedBy; got != database.PickedByRandom {
		t.Errorf("picked by %q, want random", got)
	}
	if e.polls.ended == 0 {
		t.Error("the poll was not ended at its closing time")
	}
	e.s.publishChanges(t.Context())
	if got, want := e.discord.rolloverLogs[0].next[0].PickNotes, []string{"The votes could not be read in time"}; !slices.Equal(got, want) {
		t.Errorf("admin note = %q, want %q", got, want)
	}

	// The late result is stored as history but does not change the new week.
	e.polls.votes["poll1"] = []int{5, 0}
	e.s.processPolls(t.Context())
	if got := e.activeBOTW(t).PickedBy; got != database.PickedByRandom {
		t.Errorf("picked by %q after late results, want random", got)
	}
	polls, err := e.store.MetricPolls(t.Context(), "g1", database.EventTypeBOTW)
	if err != nil {
		t.Fatalf("MetricPolls: %v", err)
	}
	if oldest := polls[len(polls)-1]; oldest.Status != database.MetricPollClosed || oldest.RepeatVotes != 5 {
		t.Errorf("late poll = %+v, want closed with 5 repeat votes", oldest)
	}
}

func TestRolloverAfterVeryShortFirstWeek(t *testing.T) {
	sunday := lastSunday()
	start := sunday.Add(-10 * time.Second)
	e := newVoteE2E(t, start, start.Add(time.Second))
	e.polls.votes["poll1"] = []int{0, 0}

	e.s.processEventCompletions(t.Context())

	got := e.activeBOTW(t)
	if got.PickedBy != database.PickedByMystery || !got.StartTime.Equal(sunday) || !got.EndTime.Equal(sunday.AddDate(0, 0, 7)) {
		t.Errorf("new event = picked by %q, %v to %v, want mystery and one week from %v", got.PickedBy, got.StartTime, got.EndTime, sunday)
	}
}

func TestRolloverOfShortWeekThatEndedBeforeItsPollWasPosted(t *testing.T) {
	sunday := lastSunday()
	e, _ := newE2E(t, fakeHiscores{"Active": 170}, "Active")
	e.createEvent(t, sunday.Add(-time.Second), sunday)

	e.s.processEventCompletions(t.Context())

	got := e.activeBOTW(t)
	if got.PickedBy != database.PickedByRandom || !got.EndTime.Equal(sunday.AddDate(0, 0, 7)) {
		t.Errorf("new event = picked by %q, ends %v, want random, %v", got.PickedBy, got.EndTime, sunday.AddDate(0, 0, 7))
	}
}

type fakeClock struct{ ticks chan time.Time }

func (c fakeClock) NewTicker(time.Duration) Ticker { return c }
func (c fakeClock) C() <-chan time.Time            { return c.ticks }
func (c fakeClock) Stop()                          {}

func TestUsedPollIsRemovedAfterTheWeekChange(t *testing.T) {
	sunday := lastSunday()
	e := newVoteE2E(t, sunday.AddDate(0, 0, -7), sunday.Add(-48*time.Hour))
	e.polls.votes["poll1"] = []int{3, 1}

	e.votes.ClosePolls(t.Context(), sunday, 0)
	e.votes.RemoveUsedPolls(t.Context(), sunday)
	if len(e.polls.removed) != 0 {
		t.Fatalf("removed %q before the week change used the result", e.polls.removed)
	}
	e.s.processEventCompletions(t.Context())
	e.s.processPolls(t.Context())
	e.s.processPolls(t.Context())
	if len(e.polls.removed) != 1 || e.polls.removed[0] != "poll1" {
		t.Errorf("removed %q, want poll1 once", e.polls.removed)
	}
	if got := e.activeBOTW(t).PickedBy; got != database.PickedByRepeat {
		t.Errorf("picked by %q, want repeat", got)
	}
	polls, err := e.store.MetricPolls(t.Context(), "g1", database.EventTypeBOTW)
	if err != nil {
		t.Fatalf("MetricPolls: %v", err)
	}
	if used := polls[len(polls)-1]; used.RepeatVotes != 3 || used.MysteryVotes != 1 {
		t.Errorf("stored votes = %+v, want 3 and 1", used)
	}
}

type recordingVotes struct{ calls []string }

func (v *recordingVotes) OpenPolls(context.Context, time.Time) []string {
	v.calls = append(v.calls, "open")
	return nil
}
func (v *recordingVotes) ClosePolls(context.Context, time.Time, time.Duration) {
	v.calls = append(v.calls, "close")
}
func (v *recordingVotes) RemoveUsedPolls(context.Context, time.Time) {
	v.calls = append(v.calls, "remove")
}

func TestCompletionTickClosesAndOpensPolls(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	votes := &recordingVotes{}
	clock := fakeClock{make(chan time.Time)}
	s := completionScheduler(&mockCompletionStore{}, &mockCompletionSnapshots{})
	s.votes, s.clock = votes, clock

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runCompletionCheck(ctx)
	}()
	clock.ticks <- time.Now()
	clock.ticks <- time.Now() // received only after the first tick is handled
	cancel()
	<-done

	if len(votes.calls) < 3 || !slices.Equal(votes.calls[:3], []string{"close", "open", "remove"}) {
		t.Errorf("poll calls = %q, want close, open and remove on the first tick", votes.calls)
	}
}
