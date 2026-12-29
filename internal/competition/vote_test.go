package competition

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"osrs-events/internal/database"
	"osrs-events/internal/firebase"
)

var (
	friday = time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	sunday = time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC)
)

type postedPoll struct {
	channel, question string
	answers           []string
	hours             int
}

// fakeBoard is a Discord with polls. Message IDs are the questions.
type fakeBoard struct {
	posted    []postedPoll
	postErr   func(question string) error
	lostReply bool // the next post succeeds but reports an error
	states    map[string]*PollState
	stateErr  error
	reads     int
	onEnd     func(messageID string)
	adminLogs []string
	logErr    error
}

func (b *fakeBoard) PostPoll(_ context.Context, channelID, question string, answers []string, hours int) (string, error) {
	if b.postErr != nil {
		if err := b.postErr(question); err != nil {
			return "", err
		}
	}
	b.posted = append(b.posted, postedPoll{channelID, question, answers, hours})
	if b.lostReply {
		b.lostReply = false
		return "", errors.New("timeout")
	}
	return question, nil
}

func (b *fakeBoard) FindPoll(_ context.Context, _, question string) (string, error) {
	if slices.ContainsFunc(b.posted, func(p postedPoll) bool { return p.question == question }) {
		return question, nil
	}
	return "", nil
}

func (b *fakeBoard) Poll(_ context.Context, _, messageID string) (*PollState, error) {
	b.reads++
	if b.stateErr != nil {
		return nil, b.stateErr
	}
	if state, ok := b.states[messageID]; ok {
		return state, nil
	}
	return &PollState{}, nil
}

func (b *fakeBoard) EndPoll(_ context.Context, _, messageID string) error {
	if b.onEnd != nil {
		b.onEnd(messageID)
	}
	return nil
}

func (b *fakeBoard) SendAdminLog(_ context.Context, channelID, message string) error {
	if b.logErr != nil {
		return b.logErr
	}
	b.adminLogs = append(b.adminLogs, channelID+": "+message)
	return nil
}

func votePool(bosses ...string) *fakeOSRSConfigProvider {
	config := &firebase.OSRSConfig{Skills: []firebase.SkillConfig{{Name: "Attack"}, {Name: "Mining"}, {Name: "Fishing"}}}
	for _, name := range bosses {
		config.Bosses = append(config.Bosses, firebase.BossConfig{Name: name, BossesToTrack: []string{name}, PointsPerKC: 1, ThresholdKC: 10})
	}
	return &fakeOSRSConfigProvider{config: config}
}

type voteEnv struct {
	store  *database.SQLiteStore
	board  *fakeBoard
	config *fakeOSRSConfigProvider
	votes  *VoteService
	events *EventService
}

// newVoteEnv sets up guild g1 with this week's boss Vorkath and skill Attack,
// running until sunday.
func newVoteEnv(t *testing.T) *voteEnv {
	t.Helper()
	store := newSQLiteStore(t)
	if err := store.SaveGuild(t.Context(), &database.Guild{GuildID: "g1", LogChannelID: "logs", BOTWChannelID: "botw"}); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}
	env := &voteEnv{store: store, board: &fakeBoard{states: map[string]*PollState{}}, config: votePool("Vorkath", "Zulrah", "Hydra", "Kraken")}
	env.restart()
	env.addEvent(t, database.EventTypeBOTW, "Vorkath", sunday.AddDate(0, 0, -7), true)
	env.addEvent(t, database.EventTypeSOTW, "Attack", sunday.AddDate(0, 0, -7), true)
	return env
}

// restart replaces the services, dropping everything kept in memory.
func (e *voteEnv) restart() {
	e.votes = NewVoteService(e.store, e.config, e.board)
	e.votes.retryInterval = time.Millisecond
	e.events = NewEventService(e.store, nil, nil, e.config)
}

func (e *voteEnv) addEvent(t *testing.T, eventType database.EventType, metric string, start time.Time, active bool) *database.Event {
	t.Helper()
	event := &database.Event{
		GuildID: "g1", Type: eventType, WeekNumber: 1, MetricJSONID: metric, BossesToTrack: `["` + metric + `"]`,
		StartTime: start, EndTime: start.AddDate(0, 0, 7), IsActive: active, PointsPerKC: 2, ThresholdKC: 10, XPThreshold: 1000,
	}
	if err := e.store.CreateEvent(t.Context(), event); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	return event
}

// addPastWeek stores a finished boss week in which each member gained the
// given KC on each of their accounts.
func (e *voteEnv) addPastWeek(t *testing.T, boss string, weeksAgo int, members map[string][]int64) {
	t.Helper()
	ctx := t.Context()
	event := e.addEvent(t, database.EventTypeBOTW, boss, sunday.AddDate(0, 0, -7*(weeksAgo+1)), false)
	for user, gains := range members {
		for _, gain := range gains {
			acc := &database.Account{RSN: user, DiscordUserID: user, IsActive: true}
			if err := e.store.SaveAccount(ctx, acc); err != nil {
				t.Fatalf("SaveAccount: %v", err)
			}
			if err := e.store.CreateSnapshot(ctx, &database.Snapshot{EventID: event.ID, AccountID: acc.ID, StartValue: 100, CurrentValue: 100 + gain}); err != nil {
				t.Fatalf("CreateSnapshot: %v", err)
			}
		}
	}
	if err := e.store.DeactivateEvent(ctx, event.ID); err != nil {
		t.Fatalf("DeactivateEvent: %v", err)
	}
}

func (e *voteEnv) poll(t *testing.T, eventType database.EventType) *database.MetricPoll {
	t.Helper()
	polls, err := e.store.MetricPolls(t.Context(), "g1", eventType)
	if err != nil {
		t.Fatalf("MetricPolls: %v", err)
	}
	if len(polls) != 1 {
		t.Fatalf("stored %s polls = %d, want 1", eventType, len(polls))
	}
	return polls[0]
}

func (e *voteEnv) prepare(t *testing.T, eventType database.EventType) *PreparedRolloverEvent {
	t.Helper()
	prepared, err := e.events.PrepareRolloverEvent(t.Context(), "g1", eventType, sunday)
	if err != nil {
		t.Fatalf("PrepareRolloverEvent: %v", err)
	}
	return prepared
}

func TestOpenPollsOnFriday(t *testing.T) {
	ctx := t.Context()
	e := newVoteEnv(t)
	e.addPastWeek(t, "Zulrah", 1, map[string][]int64{"a": {12}})

	e.votes.OpenPolls(ctx, friday.Add(-time.Second))
	if len(e.board.posted) != 0 {
		t.Fatalf("polls posted before Friday: %+v", e.board.posted)
	}
	e.votes.OpenPolls(ctx, friday)

	want := []postedPoll{
		{"botw", "Next Boss of the Week, from Sunday 4 January 2026?", []string{"Crowd favourite: Zulrah", "Run it back: Vorkath", "Mystery pick"}, 48},
		{"botw", "Next Skill of the Week, from Sunday 4 January 2026?", []string{"Run it back: Attack", "Mystery pick"}, 48}, // no skill history
	}
	if diff := cmp.Diff(want, e.board.posted, cmp.AllowUnexported(postedPoll{})); diff != "" {
		t.Errorf("posted polls mismatch (-want +got):\n%s", diff)
	}
	before := *e.poll(t, database.EventTypeBOTW)
	if before.MysteryMetric != "Hydra" && before.MysteryMetric != "Kraken" {
		t.Errorf("Mystery pick = %q, want one that is not another option", before.MysteryMetric)
	}
	if !before.ClosesAt.Equal(sunday) {
		t.Errorf("ClosesAt = %v, want %v", before.ClosesAt, sunday)
	}

	e.restart()
	e.votes.OpenPolls(ctx, friday.Add(time.Hour))
	if len(e.board.posted) != 2 {
		t.Errorf("polls after a restart = %d, want still 2", len(e.board.posted))
	}
	if diff := cmp.Diff(before, *e.poll(t, database.EventTypeBOTW)); diff != "" {
		t.Errorf("poll changed after a restart (-before +after):\n%s", diff)
	}
}

func TestOpenPollsLate(t *testing.T) {
	for _, tt := range []struct {
		now   time.Time
		hours int
	}{
		{friday.Add(20 * time.Second), 48},
		{friday.Add(10*time.Hour + time.Minute), 38},
		{sunday.Add(-5 * time.Second), 1},
	} {
		e := newVoteEnv(t)
		e.votes.OpenPolls(t.Context(), tt.now)
		if len(e.board.posted) != 2 || e.board.posted[0].hours != tt.hours {
			t.Errorf("OpenPolls(%v) posted %+v, want 2 polls of %d hours", tt.now, e.board.posted, tt.hours)
		}
	}
}

func TestOpenPollsForWeekStartedLateOnSaturday(t *testing.T) {
	e := newVoteEnv(t)
	for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
		event, err := e.store.ActiveEvent(t.Context(), "g1", eventType)
		if err != nil {
			t.Fatalf("ActiveEvent: %v", err)
		}
		if err := e.store.DeactivateEvent(t.Context(), event.ID); err != nil {
			t.Fatalf("DeactivateEvent: %v", err)
		}
	}
	start := sunday.Add(-10 * time.Minute)
	e.votes.OpenPolls(t.Context(), start)
	if len(e.board.posted) != 0 {
		t.Fatalf("polls posted while nothing runs: %+v", e.board.posted)
	}
	if err := e.events.CreateEvent(t.Context(), &database.Event{GuildID: "g1", Type: database.EventTypeBOTW, MetricJSONID: "Hydra", StartTime: start}); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	e.votes.OpenPolls(t.Context(), start.Add(time.Minute))
	if len(e.board.posted) != 1 || e.board.posted[0].hours != 1 {
		t.Fatalf("posted = %+v, want one 1-hour poll", e.board.posted)
	}
	if p := e.poll(t, database.EventTypeBOTW); !p.ClosesAt.Equal(sunday) || p.RepeatMetric != "Hydra" {
		t.Errorf("poll = %+v, want Hydra closing %v", p, sunday)
	}
}

func TestOpenPollsAdoptsPollWhoseReplyWasLost(t *testing.T) {
	e := newVoteEnv(t)
	e.board.lostReply = true
	e.votes.OpenPolls(t.Context(), friday)
	mystery := e.poll(t, database.EventTypeBOTW).MysteryMetric

	e.restart()
	e.votes.OpenPolls(t.Context(), friday.Add(time.Minute))

	if len(e.board.posted) != 2 {
		t.Errorf("posted %d polls, want 2 without a duplicate", len(e.board.posted))
	}
	p := e.poll(t, database.EventTypeBOTW)
	if p.Status != database.MetricPollOpen || p.MysteryMetric != mystery {
		t.Errorf("poll = %+v, want open with the same Mystery pick %q", p, mystery)
	}
}

func TestOpenPollsFailureIsReportedOnceAndLeavesOtherPollAlone(t *testing.T) {
	e := newVoteEnv(t)
	e.board.postErr = func(question string) error {
		if strings.Contains(question, "Boss") {
			return errors.New("Missing Permissions")
		}
		return nil
	}
	e.votes.OpenPolls(t.Context(), friday)
	e.votes.OpenPolls(t.Context(), friday.Add(time.Minute))

	if len(e.board.posted) != 1 || !strings.Contains(e.board.posted[0].question, "Skill") {
		t.Errorf("posted = %+v, want only the skill poll", e.board.posted)
	}
	if len(e.board.adminLogs) != 1 || !strings.Contains(e.board.adminLogs[0], "logs: ⚠️ The BOTW poll could not be posted: Missing Permissions") {
		t.Fatalf("admin logs = %q, want one about the BOTW poll", e.board.adminLogs)
	}
	if mystery := e.poll(t, database.EventTypeBOTW).MysteryMetric; strings.Contains(e.board.adminLogs[0], mystery) {
		t.Errorf("admin log reveals the Mystery pick: %q", e.board.adminLogs[0])
	}

	e.votes.ClosePolls(t.Context(), sunday, 0)
	if got := e.prepare(t, database.EventTypeBOTW); got.Event.PickedBy != database.PickedByRandom || got.PickNote != "no poll was posted" {
		t.Errorf("rollover = picked by %q, note %q, want random, no poll was posted", got.Event.PickedBy, got.PickNote)
	}
}

func TestOpenPollsFailureIsReportedAgainIfTheReportWasLost(t *testing.T) {
	e := newVoteEnv(t)
	e.board.postErr = func(string) error { return errors.New("down") }
	e.board.logErr = errors.New("down")
	e.votes.OpenPolls(t.Context(), friday)
	e.board.logErr = nil
	e.votes.OpenPolls(t.Context(), friday.Add(time.Minute))
	e.votes.OpenPolls(t.Context(), friday.Add(2*time.Minute))
	if len(e.board.adminLogs) != 2 {
		t.Errorf("admin logs = %q, want one per poll", e.board.adminLogs)
	}
}

func TestOpenPollsLogsEachNewReasonOnce(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	e := newVoteEnv(t)
	reasons := []string{"timeout", "Missing Permissions", "Missing Permissions", "Missing Permissions"}
	for i, reason := range reasons {
		e.board.postErr = func(string) error { return errors.New(reason) }
		e.votes.OpenPolls(t.Context(), friday.Add(time.Duration(i)*time.Minute))
	}

	for _, reason := range []string{"timeout", "Missing Permissions"} {
		if got := strings.Count(logs.String(), reason); got != 2 {
			t.Errorf("%q was logged %d times, want 2 (once per poll); log:\n%s", reason, got, logs.String())
		}
	}
	if got := len(e.board.adminLogs); got != 2 {
		t.Errorf("admin messages = %d (%q), want 2 (one per poll)", got, e.board.adminLogs)
	}
}

// A week that ended but has not rolled over yet must not get the next poll.
func TestOpenPollsWaitsForRollover(t *testing.T) {
	e := newVoteEnv(t)
	e.votes.OpenPolls(t.Context(), friday.AddDate(0, 0, 7))
	if len(e.board.posted) != 0 {
		t.Errorf("posted %+v, want nothing before the rollover", e.board.posted)
	}
}

func TestClosePollsFindsPollWhoseReplyWasLost(t *testing.T) {
	e := newVoteEnv(t)
	e.board.lostReply = true
	e.votes.OpenPolls(t.Context(), friday)
	e.board.states[e.board.posted[0].question] = &PollState{Final: true, Votes: []int{3, 1}}
	e.restart()
	e.votes.ClosePolls(t.Context(), sunday, 0)
	if p := e.poll(t, database.EventTypeBOTW); p.Status != database.MetricPollClosed || p.RepeatVotes != 3 {
		t.Errorf("poll = %+v, want closed with 3 repeat votes", p)
	}
}

func TestOpenPollsRecoversAfterFailure(t *testing.T) {
	e := newVoteEnv(t)
	e.board.postErr = func(string) error { return errors.New("down") }
	e.votes.OpenPolls(t.Context(), friday)
	e.board.postErr = nil
	e.votes.OpenPolls(t.Context(), friday.Add(time.Minute))

	if len(e.board.posted) != 2 || len(e.board.adminLogs) != 4 {
		t.Errorf("posted %d polls with admin logs %q, want 2 polls, 2 failures and 2 recoveries", len(e.board.posted), e.board.adminLogs)
	}
}

// Ticks on which there is nothing to post must not forget a reported problem.
func TestOpenPollsRecoveryIsReportedAfterRestartedWeek(t *testing.T) {
	ctx := t.Context()
	e := newVoteEnv(t)
	e.board.postErr = func(string) error { return errors.New("down") }
	e.votes.OpenPolls(ctx, friday)

	stopped, err := e.store.ActiveEvent(ctx, "g1", database.EventTypeBOTW)
	if err != nil {
		t.Fatalf("ActiveEvent: %v", err)
	}
	if err := e.store.DeactivateEvent(ctx, stopped.ID); err != nil {
		t.Fatalf("DeactivateEvent: %v", err)
	}
	e.votes.OpenPolls(ctx, friday.Add(time.Minute))

	e.addEvent(t, database.EventTypeBOTW, "Vorkath", friday.Add(2*time.Minute), true)
	e.board.postErr = nil
	e.votes.OpenPolls(ctx, friday.Add(3*time.Minute))

	if want := "logs: ✅ The BOTW poll is posted now."; !slices.Contains(e.board.adminLogs, want) {
		t.Errorf("admin logs = %q, want them to contain %q", e.board.adminLogs, want)
	}
}

func TestCrowdFavouriteScore(t *testing.T) {
	ctx := t.Context()
	e := newVoteEnv(t)
	e.addPastWeek(t, "Vorkath", 5, map[string][]int64{"a": {99}, "b": {99}, "c": {99}, "d": {99}, "e": {99}, "f": {99}})
	e.addPastWeek(t, "Zulrah", 4, map[string][]int64{"a": {6, 4}, "b": {9}, "c": {-50, 10}}) // a and c reach 10 KC
	e.addPastWeek(t, "Hydra", 3, map[string][]int64{"a": {10}})
	e.addPastWeek(t, "Removed", 2, map[string][]int64{"a": {99}, "b": {99}, "c": {99}, "d": {99}, "e": {99}})
	for i, p := range []*database.MetricPoll{
		{Status: database.MetricPollClosed, FavouriteMetric: "hydra", RepeatMetric: "Kraken", MysteryMetric: "Zulrah", FavouriteVotes: 2, RepeatVotes: 1, MysteryVotes: 50},
		{Status: database.MetricPollOpen, RepeatMetric: "Zulrah", MysteryMetric: "Kraken", RepeatVotes: 40},
	} {
		p.GuildID, p.Type, p.ClosesAt = "g1", database.EventTypeBOTW, sunday.AddDate(0, 0, -7*(i+1))
		if err := e.store.CreateMetricPoll(ctx, p); err != nil {
			t.Fatalf("CreateMetricPoll: %v", err)
		}
		if err := e.store.UpdateMetricPoll(ctx, p); err != nil {
			t.Fatalf("UpdateMetricPoll: %v", err)
		}
	}

	scores, err := e.store.MetricScores(ctx, "g1", database.EventTypeBOTW)
	if err != nil {
		t.Fatalf("MetricScores: %v", err)
	}
	want := map[string]int{"vorkath": 6, "zulrah": 2, "hydra": 3, "removed": 5, "kraken": 1}
	if diff := cmp.Diff(want, scores); diff != "" {
		t.Errorf("MetricScores mismatch (-want +got):\n%s", diff)
	}

	// Vorkath is this week's boss and Removed is not in the pool.
	e.votes.OpenPolls(ctx, friday)
	if got := e.board.posted[0].answers[0]; got != "Crowd favourite: Hydra" {
		t.Errorf("first answer = %q, want Crowd favourite: Hydra", got)
	}
}

func TestDrawMystery(t *testing.T) {
	for range 50 {
		if got := drawMystery([]string{"A", "B", "C"}, nil, "a", "B"); got != "C" {
			t.Fatalf("drawMystery() = %q, want C", got)
		}
	}
	if got := drawMystery([]string{"A"}, nil, "", "A"); got != "A" {
		t.Errorf("drawMystery(pool of one) = %q, want A", got)
	}
}

func TestClosePollsWaitsForFinalResults(t *testing.T) {
	ctx := t.Context()
	e := newVoteEnv(t)
	e.votes.OpenPolls(ctx, friday)
	boss := e.board.posted[0].question
	// Counts are visible while the poll is open, but must not be used yet.
	e.board.states[boss] = &PollState{EndsAt: sunday.Add(20 * time.Second), Votes: []int{9, 0}}
	e.board.states[e.board.posted[1].question] = &PollState{Final: true, Votes: []int{0, 0}}
	ended := 0
	e.board.onEnd = func(messageID string) {
		ended++
		if ended == 3 {
			e.board.states[messageID] = &PollState{Final: true, Votes: []int{1, 4}}
		}
	}

	e.votes.ClosePolls(ctx, sunday.Add(-time.Second), time.Second)
	if e.board.reads != 0 {
		t.Fatal("polls were read before they closed")
	}
	e.votes.ClosePolls(ctx, sunday, 5*time.Second)

	p := e.poll(t, database.EventTypeBOTW)
	if p.Status != database.MetricPollClosed || p.RepeatVotes != 1 || p.MysteryVotes != 4 {
		t.Errorf("poll = %+v, want closed with 1 repeat and 4 mystery votes", p)
	}
	reads := e.board.reads
	e.votes.ClosePolls(ctx, sunday.Add(time.Minute), time.Second)
	if e.board.reads != reads {
		t.Error("closed polls were read again")
	}
	if got := e.prepare(t, database.EventTypeBOTW); got.MetricName != p.MysteryMetric || got.Event.PickedBy != database.PickedByMystery {
		t.Errorf("next event = %q picked by %q, want the Mystery pick %q", got.MetricName, got.Event.PickedBy, p.MysteryMetric)
	}
}

func TestClosePollsStopsWaiting(t *testing.T) {
	e := newVoteEnv(t)
	e.votes.OpenPolls(t.Context(), friday)
	start := time.Now()
	e.votes.ClosePolls(t.Context(), sunday, 30*time.Millisecond)
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("ClosePolls took %v, want it to stop after its wait", d)
	}
	if got := e.prepare(t, database.EventTypeBOTW); got.Event.PickedBy != database.PickedByRandom || got.PickNote == "" {
		t.Errorf("rollover = picked by %q, note %q, want random with a note", got.Event.PickedBy, got.PickNote)
	}
}

func TestClosePollsDeletedMessage(t *testing.T) {
	e := newVoteEnv(t)
	e.votes.OpenPolls(t.Context(), friday)
	e.board.stateErr = ErrPollGone
	e.votes.ClosePolls(t.Context(), sunday, 0)
	if got := e.poll(t, database.EventTypeBOTW).Status; got != database.MetricPollFailed {
		t.Errorf("status = %q, want failed", got)
	}
	got := e.prepare(t, database.EventTypeBOTW)
	wantNote := "the poll could not be read, its message may be deleted"
	if got.Event.PickedBy != database.PickedByRandom || got.PickNote != wantNote {
		t.Errorf("rollover = picked by %q, note %q, want %q, %q", got.Event.PickedBy, got.PickNote, database.PickedByRandom, wantNote)
	}
}

func TestPollWinner(t *testing.T) {
	tests := []struct {
		name                   string
		favourite, repeat, mys int
		want                   database.PickedBy
	}{
		{"favourite", 3, 2, 1, database.PickedByFavourite},
		{"repeat", 1, 2, 1, database.PickedByRepeat},
		{"mystery", 1, 2, 3, database.PickedByMystery},
		{"tie without mystery", 2, 2, 0, database.PickedByMystery},
		{"tie with mystery", 2, 0, 2, database.PickedByMystery},
		{"no votes", 0, 0, 0, database.PickedByMystery},
		{"tie for last place", 5, 1, 1, database.PickedByFavourite},
	}
	for _, tt := range tests {
		p := &database.MetricPoll{FavouriteMetric: "F", RepeatMetric: "R", MysteryMetric: "M", FavouriteVotes: tt.favourite, RepeatVotes: tt.repeat, MysteryVotes: tt.mys}
		if got := pollWinner(p); got.pickedBy != tt.want {
			t.Errorf("%s: pollWinner() = %+v, want %q", tt.name, got, tt.want)
		}
	}
}

// savePoll stores p as a closed poll for the week starting on sunday.
func (e *voteEnv) savePoll(t *testing.T, p *database.MetricPoll) {
	t.Helper()
	p.GuildID, p.ClosesAt, p.MessageID, p.Status = "g1", sunday, "m", database.MetricPollClosed
	if err := e.store.CreateMetricPoll(t.Context(), p); err != nil {
		t.Fatalf("CreateMetricPoll: %v", err)
	}
	if err := e.store.UpdateMetricPoll(t.Context(), p); err != nil {
		t.Fatalf("UpdateMetricPoll: %v", err)
	}
}

func TestRolloverWhenWinnerLeftThePool(t *testing.T) {
	t.Run("run it back keeps this week's settings", func(t *testing.T) {
		e := newVoteEnv(t)
		e.savePoll(t, &database.MetricPoll{Type: database.EventTypeBOTW, RepeatMetric: "Vorkath", MysteryMetric: "Zulrah", RepeatVotes: 1})
		e.config.config = votePool("Zulrah").config
		got := e.prepare(t, database.EventTypeBOTW)
		if got.MetricName != "Vorkath" {
			t.Errorf("MetricName = %q, want Vorkath", got.MetricName)
		}
		want := &database.Event{
			GuildID: "g1", Type: database.EventTypeBOTW, WeekNumber: 2, MetricJSONID: "Vorkath", BossesToTrack: `["Vorkath"]`,
			StartTime: sunday, PointsPerKC: 2, ThresholdKC: 10, XPThreshold: 1000, PickedBy: database.PickedByRepeat,
		}
		// CreateEvent sets these two.
		if diff := cmp.Diff(want, got.Event, cmpopts.IgnoreFields(database.Event{}, "EndTime", "IsActive")); diff != "" {
			t.Errorf("next event mismatch (-want +got):\n%s", diff)
		}
	})
	t.Run("favourite falls back to a random draw", func(t *testing.T) {
		e := newVoteEnv(t)
		e.savePoll(t, &database.MetricPoll{Type: database.EventTypeBOTW, FavouriteMetric: "Hydra", RepeatMetric: "Vorkath", MysteryMetric: "Zulrah", FavouriteVotes: 1})
		e.config.config = votePool("Zulrah").config
		got := e.prepare(t, database.EventTypeBOTW)
		wantNote := "Hydra was chosen but is no longer in the pool"
		if got.MetricName != "Zulrah" || got.Event.PickedBy != database.PickedByRandom || got.PickNote != wantNote {
			t.Errorf("next event = %q picked by %q, note %q, want %q, %q, %q",
				got.MetricName, got.Event.PickedBy, got.PickNote, "Zulrah", database.PickedByRandom, wantNote)
		}
	})
}

func TestRolloverUsesChosenMetric(t *testing.T) {
	tests := []struct {
		eventType     database.EventType
		voted, forced string
	}{
		{database.EventTypeBOTW, "Hydra", "Kraken"},
		{database.EventTypeSOTW, "Mining", "Fishing"},
	}
	for _, tt := range tests {
		t.Run(string(tt.eventType), func(t *testing.T) {
			e := newVoteEnv(t)
			wantNext := func(metric string, pickedBy database.PickedBy) {
				t.Helper()
				for range 20 { // a random draw would not keep giving the same metric
					got := e.prepare(t, tt.eventType)
					if got.MetricName != metric || got.Event.MetricJSONID != metric || got.Event.PickedBy != pickedBy {
						t.Fatalf("next event = %q (stored as %q) picked by %q, want %q picked by %q",
							got.MetricName, got.Event.MetricJSONID, got.Event.PickedBy, metric, pickedBy)
					}
				}
			}

			e.savePoll(t, &database.MetricPoll{Type: tt.eventType, RepeatMetric: "Other", MysteryMetric: tt.voted, MysteryVotes: 1})
			wantNext(tt.voted, database.PickedByMystery)
			if _, err := e.votes.ForceNext(t.Context(), "g1", tt.eventType, tt.forced); err != nil {
				t.Fatalf("ForceNext(%q): %v", tt.forced, err)
			}
			wantNext(tt.forced, database.PickedByAdmin)
		})
	}
}

func TestForceNext(t *testing.T) {
	ctx := t.Context()
	e := newVoteEnv(t)
	force := func(name string) {
		t.Helper()
		if _, err := e.votes.ForceNext(ctx, "g1", database.EventTypeBOTW, name); err != nil {
			t.Fatalf("ForceNext(%q): %v", name, err)
		}
	}
	wantForced := func(when, name string) {
		t.Helper()
		if got := e.prepare(t, database.EventTypeBOTW); got.MetricName != name || got.Event.PickedBy != database.PickedByAdmin || got.PickNote != "" {
			t.Errorf("forced %s: next event = %q picked by %q, note %q, want %s by an admin", when, got.MetricName, got.Event.PickedBy, got.PickNote, name)
		}
	}

	force(" kraken ")
	wantForced("before the poll", "Kraken")
	e.votes.OpenPolls(ctx, friday)
	force("Hydra")
	wantForced("during the poll", "Hydra")
	for _, p := range e.board.posted {
		e.board.states[p.question] = &PollState{Final: true, Votes: []int{7, 0}}
	}
	e.votes.ClosePolls(ctx, sunday, 0)
	force("Zulrah")
	wantForced("after the poll", "Zulrah")

	if _, err := e.votes.ForceNext(ctx, "g1", database.EventTypeBOTW, "Bob"); !errors.Is(err, ErrMetricNotInPool) {
		t.Errorf("ForceNext(unknown boss) error = %v, want ErrMetricNotInPool", err)
	}

	// The forced pick is for one week only.
	old, err := e.store.ActiveEvent(ctx, "g1", database.EventTypeBOTW)
	if err != nil {
		t.Fatalf("ActiveEvent: %v", err)
	}
	if err := e.store.DeactivateEvent(ctx, old.ID); err != nil {
		t.Fatalf("DeactivateEvent: %v", err)
	}
	if _, err := e.votes.ForceNext(ctx, "g1", database.EventTypeBOTW, "Hydra"); err == nil {
		t.Error("ForceNext() without a running event succeeded, want an error")
	}
	e.addEvent(t, database.EventTypeBOTW, "Zulrah", sunday, true)
	next, err := e.events.PrepareRolloverEvent(ctx, "g1", database.EventTypeBOTW, sunday.AddDate(0, 0, 7))
	if err != nil {
		t.Fatalf("PrepareRolloverEvent: %v", err)
	}
	if next.Event.PickedBy != database.PickedByRandom {
		t.Errorf("the week after was picked by %q, want random", next.Event.PickedBy)
	}
}
