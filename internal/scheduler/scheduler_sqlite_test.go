package scheduler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/firebase"
	"osrs-events/internal/osrs"
)

// These tests run the scheduler's jobs end to end: a real in-memory SQLite
// store and the real competition services, with fake hiscores and Discord.

// fakeHiscores returns Vorkath KC per RSN; unknown RSNs are not on the hiscores.
type fakeHiscores map[string]int

func (f fakeHiscores) PlayerStats(_ context.Context, rsn string) (*osrs.PlayerStats, error) {
	kc, ok := f[rsn]
	if !ok {
		return nil, &osrs.PlayerNotFoundError{RSN: rsn}
	}
	return &osrs.PlayerStats{
		Activities: []osrs.Activity{{Name: "Vorkath", Score: kc}},
		Skills:     []osrs.Skill{{Name: "Fishing"}},
	}, nil
}

type vorkathOnlyConfig struct{}

func (vorkathOnlyConfig) FetchOSRSConfig(context.Context) (*firebase.OSRSConfig, error) {
	return &firebase.OSRSConfig{Bosses: []firebase.BossConfig{{
		Name: "Vorkath", BossesToTrack: []string{"Vorkath"}, PointsPerKC: 1, ThresholdKC: 50,
	}}}, nil
}

// bossAndSkillConfig also has a skill in its pool.
type bossAndSkillConfig struct{}

func (bossAndSkillConfig) FetchOSRSConfig(ctx context.Context) (*firebase.OSRSConfig, error) {
	config, err := vorkathOnlyConfig{}.FetchOSRSConfig(ctx)
	config.Skills = []firebase.SkillConfig{{Name: "Fishing", XPThreshold: 1000}}
	return config, err
}

// recordingDiscord records what the scheduler asked Discord to do.
type recordingDiscord struct {
	published    []string // guild, with "+" after a start or a week change
	publishErr   error
	problems     []string // "problem: message"
	solved       []string // problem
	missing      []string // RSNs of the last hourly update
	rolloverLogs []rolloverLog
	dms          []string // RSNs, also of messages that failed
	dmErr        error
	started      []string        // guild
	notStarted   []string        // "guild: error"
	notIn        map[string]bool // guilds that the bot was removed from
}

type rolloverLog struct {
	channelID       string
	completed, next []RolloverEvent
	unresolvedRSNs  []string
}

func (r *recordingDiscord) Publish(_ context.Context, guildID string, startOrWeekChange bool) error {
	if startOrWeekChange {
		guildID += "+"
	}
	r.published = append(r.published, guildID)
	return r.publishErr
}

func (r *recordingDiscord) IsIn(guildID string) bool { return !r.notIn[guildID] }

func (r *recordingDiscord) WeekStarted(_ context.Context, guildID string, _ *competition.StartedWeek) {
	r.started = append(r.started, guildID)
}

func (r *recordingDiscord) WeekNotStarted(_ context.Context, guildID string, err error) {
	r.notStarted = append(r.notStarted, guildID+": "+err.Error())
}

func (r *recordingDiscord) Remind(context.Context, string) {}

func (r *recordingDiscord) Report(_ context.Context, _, problem, message string) {
	r.problems = append(r.problems, problem+": "+message)
}

func (r *recordingDiscord) Solve(_ context.Context, _, problem, _ string) {
	r.solved = append(r.solved, problem)
}

func (r *recordingDiscord) ReportMissingAccounts(_ context.Context, _ string, missing []*database.MissingAccountNotification) {
	r.missing = nil
	for _, m := range missing {
		r.missing = append(r.missing, m.RSN)
	}
}

func (r *recordingDiscord) SendRolloverCompleteLog(_ context.Context, channelID string, completed, next []RolloverEvent, unresolvedRSNs []string) {
	r.rolloverLogs = append(r.rolloverLogs, rolloverLog{channelID, completed, next, unresolvedRSNs})
}

func (r *recordingDiscord) SendAccountNotFoundDM(_ context.Context, missing *database.MissingAccountNotification) error {
	r.dms = append(r.dms, missing.RSN)
	return r.dmErr
}

type e2e struct {
	store   *database.SQLiteStore
	discord *recordingDiscord
	polls   *fakePolls
	votes   *competition.VoteService
	s       *Scheduler
}

// newE2E sets up guild g1 (log channel "logs") with one participant per RSN.
func newE2E(t *testing.T, hiscores fakeHiscores, rsns ...string) (*e2e, map[string]*database.Account) {
	t.Helper()
	ctx := t.Context()
	store, err := database.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.SaveGuild(ctx, &database.Guild{GuildID: "g1", LogChannelID: "logs"}); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}
	accounts := make(map[string]*database.Account)
	for _, rsn := range rsns {
		user := "user-" + rsn
		if err := store.EnsureParticipant(ctx, user, "g1"); err != nil {
			t.Fatalf("EnsureParticipant: %v", err)
		}
		acc := &database.Account{RSN: rsn, DiscordUserID: user, IsActive: true}
		if err := store.SaveAccount(ctx, acc); err != nil {
			t.Fatalf("SaveAccount: %v", err)
		}
		accounts[rsn] = acc
	}
	snapshots := competition.NewSnapshotService(store, hiscores)
	points := competition.NewPointsService(store, time.Date(2020, 1, 5, 0, 0, 0, 0, time.UTC))
	events := competition.NewEventService(store, snapshots, vorkathOnlyConfig{})
	discord := &recordingDiscord{}
	polls := &fakePolls{votes: map[string][]int{}}
	votes := competition.NewVoteService(store, vorkathOnlyConfig{}, polls, discord)
	s := New(store, events, snapshots, points, votes, discord, discord, noopRanks{}, discord, discord)
	s.pollResultWait = 0
	return &e2e{store, discord, polls, votes, s}, accounts
}

func (e *e2e) createEvent(t *testing.T, start, end time.Time) *database.Event {
	t.Helper()
	ev := &database.Event{
		GuildID: "g1", Type: database.EventTypeBOTW, WeekNumber: 1, MetricJSONID: "Vorkath",
		BossesToTrack: `["Vorkath"]`, StartTime: start, EndTime: end, IsActive: true,
		PointsPerKC: 1, ThresholdKC: 50,
	}
	if err := e.store.CreateEvent(t.Context(), ev); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	return ev
}

func (e *e2e) snapshot(t *testing.T, eventID, accountID, start, current int64) {
	t.Helper()
	if err := e.store.CreateSnapshot(t.Context(), &database.Snapshot{EventID: eventID, AccountID: accountID, StartValue: start, CurrentValue: current}); err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}
}

// values returns [start, current] of an account's snapshot, or nil.
func (e *e2e) values(t *testing.T, eventID, accountID int64) []int64 {
	t.Helper()
	snap, err := e.store.Snapshot(t.Context(), eventID, accountID)
	if errors.Is(err, database.ErrNotFound) {
		return nil
	}
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	return []int64{snap.StartValue, snap.CurrentValue}
}

// totalPoints returns a member's points over all quarters.
func (e *e2e) totalPoints(t *testing.T, rsn string) int {
	t.Helper()
	total, err := e.store.TotalPoints(t.Context(), "g1", "user-"+rsn)
	if err != nil {
		t.Fatalf("TotalPoints(%s): %v", rsn, err)
	}
	return total
}

// captureLog sends the standard logger's output to a buffer for the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

func TestRolloverEndToEnd(t *testing.T) {
	ctx := t.Context()
	// Renamed is no longer on the hiscores.
	e, acc := newE2E(t, fakeHiscores{"Active": 170, "Casual": 30}, "Active", "Casual", "Renamed")
	end := time.Now().UTC().Add(-time.Hour)
	old := e.createEvent(t, end.Add(-7*24*time.Hour), end)
	e.snapshot(t, old.ID, acc["Active"].ID, 100, 150)
	e.snapshot(t, old.ID, acc["Casual"].ID, 20, 25)
	e.snapshot(t, old.ID, acc["Renamed"].ID, 5, 5)

	e.s.processEventCompletions(ctx)
	if e.discord.published != nil || e.discord.rolloverLogs != nil || e.discord.dms != nil {
		t.Error("the week change waited for Discord")
	}
	e.s.publishChanges(ctx)

	// Final values are refreshed before points: Active gained 70 KC
	// (minimum and first place), Casual 10 KC (below the 50 KC threshold).
	for rsn, want := range map[string]int{"Active": 8000, "Casual": 0, "Renamed": 0} {
		if got := e.totalPoints(t, rsn); got != want {
			t.Errorf("%s points = %d, want %d", rsn, got, want)
		}
	}
	if got, err := e.store.Event(ctx, old.ID); err != nil || got.IsActive {
		t.Errorf("old event after rollover = %+v, %v, want inactive", got, err)
	}

	next, err := e.store.ActiveEvent(ctx, "g1", database.EventTypeBOTW)
	if err != nil {
		t.Fatalf("ActiveEvent after rollover: %v", err)
	}
	if next.WeekNumber != 2 || !next.StartTime.Equal(end) {
		t.Errorf("new event = {WeekNumber: %d, StartTime: %v}, want {2, %v}", next.WeekNumber, next.StartTime, end)
	}
	// The new event starts from the stats fetched for the old one.
	for rsn, want := range map[string][]int64{"Active": {170, 170}, "Casual": {30, 30}, "Renamed": nil} {
		if diff := cmp.Diff(want, e.values(t, next.ID, acc[rsn].ID)); diff != "" {
			t.Errorf("%s snapshot in new event mismatch (-want +got):\n%s", rsn, diff)
		}
	}

	wantLog := []rolloverLog{{
		channelID: "logs",
		completed: []RolloverEvent{{EventType: database.EventTypeBOTW, MetricName: "Vorkath", WeekNumber: 1,
			Payout: competition.WeekPayout{Members: 1, Start: time.Date(2020, 1, 5, 0, 0, 0, 0, time.UTC)}}},
		next: []RolloverEvent{{EventType: database.EventTypeBOTW, MetricName: "Vorkath", WeekNumber: 2,
			PickedBy: database.PickedByRandom, PickNotes: []string{"No poll was posted"}}},
		unresolvedRSNs: []string{"Renamed"},
	}}
	if diff := cmp.Diff(wantLog, e.discord.rolloverLogs, cmp.AllowUnexported(rolloverLog{})); diff != "" {
		t.Errorf("Rollover Log mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"Renamed"}, e.discord.dms); diff != "" {
		t.Errorf("missing account DMs mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"g1+"}, e.discord.published); diff != "" {
		t.Errorf("published mismatch (-want +got):\n%s", diff)
	}
}

// meetingStore begins something in the middle of a week change, when the old week
// is closed and the new one is not saved yet, and gives it time to finish.
type meetingStore struct {
	Store
	meanwhile func()
	done      chan struct{}
}

func (s *meetingStore) DeactivateEvent(ctx context.Context, eventID int64) error {
	err := s.Store.DeactivateEvent(ctx, eventID)
	go func() {
		defer close(s.done)
		s.meanwhile()
	}()
	select {
	case <-s.done:
	case <-time.After(300 * time.Millisecond): // it waits for the week change, as it must
	}
	return err
}

func TestAStartWaitsForAWeekChange(t *testing.T) {
	ctx := t.Context()
	e, acc := newE2E(t, fakeHiscores{"Active": 170}, "Active")
	end := time.Now().UTC().Add(-time.Hour)
	old := e.createEvent(t, end.AddDate(0, 0, -7), end)
	e.snapshot(t, old.ID, acc["Active"].ID, 100, 150)
	skill := &database.Event{GuildID: "g1", Type: database.EventTypeSOTW, WeekNumber: 1, MetricJSONID: "Fishing", BossesToTrack: "[]", StartTime: end, EndTime: end.AddDate(0, 0, 7), IsActive: true}
	if err := e.store.CreateEvent(ctx, skill); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	meeting := &meetingStore{Store: e.s.store, done: make(chan struct{})}
	meeting.meanwhile = func() {
		if !e.s.startWeek(ctx, "g1") {
			t.Error("the start failed, want it to see that the new week runs")
		}
	}
	e.s.store = meeting

	e.s.processEventCompletions(ctx)
	<-meeting.done
	e.s.publishChanges(ctx)

	if len(e.discord.started) != 0 || len(e.discord.notStarted) != 0 {
		t.Errorf("started = %q, failed = %q, want nothing to start by itself", e.discord.started, e.discord.notStarted)
	}
	if len(e.discord.problems) != 0 || len(e.discord.rolloverLogs) != 1 {
		t.Errorf("problems = %q and %d Rollover Logs, want none and one", e.discord.problems, len(e.discord.rolloverLogs))
	}
	events, err := e.store.AllEventsByGuildAndType(ctx, "g1", database.EventTypeBOTW)
	if err != nil || len(events) != 2 || !events[0].StartTime.Equal(end) || !events[0].IsActive {
		t.Errorf("Boss events = %+v, %v, want the old week and the new one from %v", events, err, end)
	}
}

func TestPendingEventStartEndToEnd(t *testing.T) {
	ctx := t.Context()
	e, acc := newE2E(t, fakeHiscores{"Active": 170}, "Active")
	now := time.Now().UTC()
	ev := e.createEvent(t, now.Add(-2*time.Minute), now.Add(7*24*time.Hour))

	e.s.processPendingEventStarts(ctx)
	e.s.publishChanges(ctx)

	if diff := cmp.Diff([]int64{170, 170}, e.values(t, ev.ID, acc["Active"].ID)); diff != "" {
		t.Errorf("initial snapshot mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"g1"}, e.discord.published); diff != "" {
		t.Errorf("published mismatch (-want +got):\n%s", diff)
	}

	// The next tick sees the snapshots and does nothing.
	e.s.processPendingEventStarts(ctx)
	e.s.publishChanges(ctx)
	if got := len(e.discord.published); got != 1 {
		t.Errorf("published %d times after the second tick, want 1", got)
	}
}

func TestHourlyUpdateEndToEnd(t *testing.T) {
	ctx := t.Context()
	e, acc := newE2E(t, fakeHiscores{"Active": 170}, "Active", "Renamed")
	now := time.Now().UTC()
	ev := e.createEvent(t, now.Add(-24*time.Hour), now.Add(6*24*time.Hour))
	e.snapshot(t, ev.ID, acc["Active"].ID, 100, 100)
	e.snapshot(t, ev.ID, acc["Renamed"].ID, 5, 5)
	logs := captureLog(t)

	e.s.updateAll(ctx)

	if diff := cmp.Diff([]int64{100, 170}, e.values(t, ev.ID, acc["Active"].ID)); diff != "" {
		t.Errorf("Active snapshot mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]int64{5, 5}, e.values(t, ev.ID, acc["Renamed"].ID)); diff != "" {
		t.Errorf("Renamed snapshot mismatch (-want +got):\n%s", diff)
	}
	unresolved, err := e.store.UnresolvedMissingAccountNotificationsByGuild(ctx, "g1")
	if err != nil {
		t.Fatalf("UnresolvedMissingAccountNotificationsByGuild: %v", err)
	}
	if len(unresolved) != 1 || unresolved[0].RSN != "Renamed" || unresolved[0].DMSentAt == nil {
		t.Errorf("unresolved notifications = %+v, want Renamed with its DM sent", unresolved)
	}
	if diff := cmp.Diff([]string{"g1"}, e.discord.published); diff != "" {
		t.Errorf("published mismatch (-want +got):\n%s", diff)
	}
	if want := "[Guild g1] 1 accounts failed: not on hiscores (1): Renamed"; !strings.Contains(logs.String(), want) {
		t.Errorf("log output missing %q:\n%s", want, logs.String())
	}

	// Renamed is found again on the next run: its notification is resolved.
	e.s.snapshots = competition.NewSnapshotService(e.store, fakeHiscores{"Active": 171, "Renamed": 9})
	e.s.updateAll(ctx)
	unresolved, err = e.store.UnresolvedMissingAccountNotificationsByGuild(ctx, "g1")
	if err != nil {
		t.Fatalf("UnresolvedMissingAccountNotificationsByGuild: %v", err)
	}
	if len(unresolved) != 0 {
		t.Errorf("unresolved notifications after the account is found = %+v, want none", unresolved)
	}
	if got := len(e.discord.dms); got != 1 {
		t.Errorf("DMs sent = %d, want 1", got)
	}
}

func TestNoMessageAboutAMissingAccountAfterItsOwnerLeft(t *testing.T) {
	ctx := t.Context()
	e, _ := newE2E(t, fakeHiscores{"Active": 170, "Other": 3}, "Active", "Other", "Renamed")
	now := time.Now().UTC()
	e.createEvent(t, now.Add(-24*time.Hour), now.Add(6*24*time.Hour))
	e.discord.dmErr = errors.New("no answer from Discord")
	e.s.updateAll(ctx)
	e.s.updateAll(ctx)
	if got := len(e.discord.dms); got != 2 {
		t.Fatalf("%d tries while the message fails, want 2", got)
	}

	e.discord.dmErr = nil
	if _, err := e.store.SyncMembers(ctx, "g1", []string{"user-Active", "user-Other"}, func(string) bool { return false }, func(int) int { return 1 }); err != nil {
		t.Fatal(err)
	}
	e.s.updateAll(ctx)
	if got := len(e.discord.dms); got != 2 {
		t.Errorf("%d messages after the member left, want none", got-2)
	}
}

// removingHiscores runs remove while the bot looks up an account.
type removingHiscores struct {
	fakeHiscores
	rsn    string
	remove func()
}

func (h removingHiscores) PlayerStats(ctx context.Context, rsn string) (*osrs.PlayerStats, error) {
	if rsn == h.rsn {
		h.remove()
	}
	return h.fakeHiscores.PlayerStats(ctx, rsn)
}

func TestAccountRemovedDuringTheHourlyUpdate(t *testing.T) {
	ctx := t.Context()
	names := []string{"Removed"}
	kills := fakeHiscores{"Removed": 9}
	for i := range 10 {
		name := fmt.Sprintf("Active %d", i)
		names = append(names, name)
		kills[name] = 170
	}
	e, acc := newE2E(t, kills, names...)
	now := time.Now().UTC()
	ev := e.createEvent(t, now.Add(-24*time.Hour), now.Add(6*24*time.Hour))
	for _, name := range names[1:] {
		e.snapshot(t, ev.ID, acc[name].ID, 100, 100)
	}
	e.s.snapshots = competition.NewSnapshotService(e.store, removingHiscores{kills, "Removed", func() {
		if removed, err := e.store.RemoveAccount(ctx, acc["Removed"].ID, "user-Removed", "Removed"); err != nil || !removed {
			t.Errorf("RemoveAccount() = %v, %v", removed, err)
		}
	}})
	logs := captureLog(t)
	e.s.updateAll(ctx)

	for _, name := range names[1:] {
		if diff := cmp.Diff([]int64{100, 170}, e.values(t, ev.ID, acc[name].ID)); diff != "" {
			t.Errorf("snapshot of %s (-want +got):\n%s", name, diff)
		}
	}
	if strings.Contains(logs.String(), "Failed") { // the accounts have no order, so the others can all come first
		t.Errorf("the update did not go through:\n%s", logs)
	}
}

// duplicateEventsStore reports two active BOTW events for g1.
type duplicateEventsStore struct {
	*mockCompletionStore
	active []*database.Event
}

func (s *duplicateEventsStore) AllActiveEvents(context.Context) ([]*database.Event, error) {
	return s.active, nil
}

func TestCleanupStaleActiveEventsCompletesAllButNewest(t *testing.T) {
	now := time.Now().UTC()
	store := &duplicateEventsStore{
		mockCompletionStore: &mockCompletionStore{},
		active: []*database.Event{
			{ID: 1, GuildID: "g1", Type: database.EventTypeBOTW, StartTime: now.Add(-14 * 24 * time.Hour)},
			{ID: 2, GuildID: "g1", Type: database.EventTypeBOTW, StartTime: now.Add(-time.Hour)},
			{ID: 3, GuildID: "g1", Type: database.EventTypeBOTW, StartTime: now.Add(-7 * 24 * time.Hour)},
			{ID: 4, GuildID: "g1", Type: database.EventTypeSOTW, StartTime: now.Add(-time.Hour)},
		},
	}
	snapshots := &mockCompletionSnapshots{}
	s := completionScheduler(store.mockCompletionStore, snapshots)
	s.store = store

	s.cleanupStaleActiveEvents(t.Context())

	if diff := cmp.Diff([]int64{3, 1}, store.deactivatedIDs); diff != "" {
		t.Errorf("deactivated events mismatch (-want +got):\n%s", diff)
	}
	if snapshots.calcCount != 2 {
		t.Errorf("PayWeek calls = %d, want 2", snapshots.calcCount)
	}
}

func TestLogParkedAccounts(t *testing.T) {
	logs := captureLog(t)
	logParkedAccounts("g1", []competition.ParkedAccount{
		{GuildID: "g1", RSN: "Zed"},
		{GuildID: "g2", RSN: "Other"},
		{GuildID: "g1", RSN: "Abe"},
	})
	logParkedAccounts("g3", nil)

	got := logs.String()
	if want := "[Guild g1] 2 accounts parked (not on hiscores for 2+ days, rechecked daily): Abe, Zed"; !strings.Contains(got, want) {
		t.Errorf("log output missing %q:\n%s", want, got)
	}
	if strings.Contains(got, "g3") || strings.Contains(got, "Other") {
		t.Errorf("log output mentions another guild's accounts:\n%s", got)
	}
}

func TestLogFailedUpdatesGroupsByReason(t *testing.T) {
	logs := captureLog(t)
	logFailedUpdates("g1", []competition.FailedAccountUpdate{
		{GuildID: "g1", RSN: "Bob", Error: &osrs.PlayerNotFoundError{RSN: "Bob"}},
		{GuildID: "g1", RSN: "Amy", Error: &osrs.PlayerNotFoundError{RSN: "Amy"}},
		{GuildID: "g1", RSN: "Cat", Error: &osrs.RateLimitError{Message: "429"}},
		{GuildID: "g2", RSN: "Other", Error: &osrs.RateLimitError{Message: "429"}},
	})

	want := "[Guild g1] 3 accounts failed: not on hiscores (2): Amy, Bob; rate limited (1): Cat"
	if got := logs.String(); !strings.Contains(got, want) {
		t.Errorf("log output missing %q:\n%s", want, got)
	}
}

func TestHourlyUpdateDeactivatesLongMissingAccounts(t *testing.T) {
	ctx := t.Context()
	e, acc := newE2E(t, fakeHiscores{"Active": 170}, "Active", "Renamed")
	now := time.Now().UTC()
	ev := e.createEvent(t, now.Add(-24*time.Hour), now.Add(6*24*time.Hour))
	e.snapshot(t, ev.ID, acc["Active"].ID, 100, 100)
	e.snapshot(t, ev.ID, acc["Renamed"].ID, 5, 5)
	// Renamed has been missing for 30 days and was parked (rechecked an hour ago).
	if err := e.store.UpsertMissingAccountNotificationFailure(ctx, &database.MissingAccountNotification{
		AccountID: acc["Renamed"].ID, DiscordUserID: "user-Renamed", GuildID: "g1", RSN: "Renamed",
		FirstFailedAt: now.Add(-30 * 24 * time.Hour), LastFailedAt: now.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("UpsertMissingAccountNotificationFailure: %v", err)
	}
	logs := captureLog(t)

	e.s.updateAll(ctx)

	got, err := e.store.Account(ctx, acc["Renamed"].ID)
	if err != nil {
		t.Fatalf("Account: %v", err)
	}
	if got.IsActive {
		t.Error("Renamed is still active, want it deactivated")
	}
	unresolved, err := e.store.UnresolvedMissingAccountNotificationsByGuild(ctx, "g1")
	if err != nil {
		t.Fatalf("UnresolvedMissingAccountNotificationsByGuild: %v", err)
	}
	if len(unresolved) != 0 {
		t.Errorf("unresolved notifications = %+v, want none", unresolved)
	}
	if want := "[Guild g1] Deactivated 1 accounts missing from the hiscores for 4+ weeks (adding or renaming them reactivates): Renamed"; !strings.Contains(logs.String(), want) {
		t.Errorf("log output missing %q:\n%s", want, logs.String())
	}

	// Deactivated accounts are no longer fetched.
	active, err := e.store.AccountsByGuild(ctx, "g1")
	if err != nil {
		t.Fatalf("AccountsByGuild: %v", err)
	}
	if len(active) != 1 || active[0].RSN != "Active" {
		t.Errorf("active accounts = %+v, want only Active", active)
	}
}
