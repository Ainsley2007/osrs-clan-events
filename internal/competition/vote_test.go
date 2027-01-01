package competition

import (
	"context"
	"errors"
	"fmt"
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
	posted       []postedPoll
	postErr      func(question string) error
	lostReply    bool // the next post succeeds but reports an error
	states       map[string]*PollState
	stateErr     error
	reads        int
	onEnd        func(messageID string)
	removed      []string // message IDs
	removeErr    error
	resultPosted bool // Discord posted the results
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

func (b *fakeBoard) FindPoll(_ context.Context, _, question string, known []string) (string, error) {
	if !slices.Contains(known, question) && slices.ContainsFunc(b.posted, func(p postedPoll) bool { return p.question == question }) {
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

func (b *fakeBoard) RemovePoll(_ context.Context, _, messageID string) (bool, error) {
	if b.removeErr != nil {
		return false, b.removeErr
	}
	b.removed = append(b.removed, messageID)
	return b.resultPosted, nil
}

func (b *fakeBoard) IsVisible(context.Context, string) (bool, error) { return false, nil }

// fakeProblems records what the admins read, once per problem.
type fakeProblems struct {
	open     map[string]bool
	messages []string
}

func (p *fakeProblems) Report(_ context.Context, _, problem, message string) {
	if !p.open[problem] {
		p.open[problem] = true
		p.messages = append(p.messages, message)
	}
}

func (p *fakeProblems) Solve(_ context.Context, _, problem, message string) {
	if p.open[problem] {
		delete(p.open, problem)
		p.messages = append(p.messages, message)
	}
}

func (p *fakeProblems) ReportMissingAccounts(context.Context, string, []*database.MissingAccountNotification) {
}

func votePool(bosses ...string) *fakeOSRSConfigProvider {
	config := &firebase.OSRSConfig{Skills: []firebase.SkillConfig{{Name: "Attack"}, {Name: "Mining"}, {Name: "Fishing"}}}
	for _, name := range bosses {
		config.Bosses = append(config.Bosses, firebase.BossConfig{Name: name, BossesToTrack: []string{name}, PointsPerKC: 1, ThresholdKC: 10})
	}
	return &fakeOSRSConfigProvider{config: config}
}

type voteEnv struct {
	store    *database.SQLiteStore
	board    *fakeBoard
	problems *fakeProblems
	config   *fakeOSRSConfigProvider
	votes    *VoteService
	events   *EventService
}

// newVoteEnv sets up guild g1 with this week's boss Vorkath and skill Attack,
// running until sunday.
func newVoteEnv(t *testing.T) *voteEnv {
	t.Helper()
	store := newSQLiteStore(t)
	if err := store.SaveGuild(t.Context(), &database.Guild{GuildID: "g1", LogChannelID: "logs", VoteChannelID: "vote"}); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}
	env := &voteEnv{store: store, board: &fakeBoard{states: map[string]*PollState{}}, problems: &fakeProblems{open: map[string]bool{}}, config: votePool("Vorkath", "Zulrah", "Hydra", "Kraken")}
	env.restart()
	env.addEvent(t, database.EventTypeBOTW, "Vorkath", sunday.AddDate(0, 0, -7), true)
	env.addEvent(t, database.EventTypeSOTW, "Attack", sunday.AddDate(0, 0, -7), true)
	return env
}

// restart replaces the services, dropping everything kept in memory.
func (e *voteEnv) restart() {
	e.votes = NewVoteService(e.store, e.config, e.board, e.problems)
	e.votes.retryInterval = time.Millisecond
	e.events = NewEventService(e.store, nil, e.config)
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
		{"vote", "Which boss for week 1?", []string{"Crowd favourite: Zulrah", "Run it back: Vorkath", "Mystery pick"}, 48},
		{"vote", "Which skill for week 1?", []string{"Run it back: Attack", "Mystery pick"}, 48}, // no skill history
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
		if strings.Contains(question, "boss") {
			return errors.New("Missing Permissions")
		}
		return nil
	}
	e.votes.OpenPolls(t.Context(), friday)
	e.votes.OpenPolls(t.Context(), friday.Add(time.Minute))

	if len(e.board.posted) != 1 || !strings.Contains(e.board.posted[0].question, "skill") {
		t.Errorf("posted = %+v, want only the skill poll", e.board.posted)
	}
	if len(e.problems.messages) != 1 || !strings.Contains(e.problems.messages[0], "⚠️ The poll for the Boss of the Week could not be posted: Missing Permissions. The bot keeps trying. Without a poll the next boss is random.") {
		t.Fatalf("admin logs = %q, want one about the poll for the boss", e.problems.messages)
	}
	if mystery := e.poll(t, database.EventTypeBOTW).MysteryMetric; strings.Contains(e.problems.messages[0], mystery) {
		t.Errorf("admin log reveals the Mystery pick: %q", e.problems.messages[0])
	}

	e.votes.ClosePolls(t.Context(), sunday, 0)
	if got := e.prepare(t, database.EventTypeBOTW); got.Event.PickedBy != database.PickedByRandom || !slices.Equal(got.PickNotes, []string{"No poll was posted"}) {
		t.Errorf("rollover = picked by %q, note %q, want random, No poll was posted", got.Event.PickedBy, got.PickNotes)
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

	if len(e.board.posted) != 2 || len(e.problems.messages) != 4 {
		t.Errorf("posted %d polls with admin logs %q, want 2 polls, 2 failures and 2 recoveries", len(e.board.posted), e.problems.messages)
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

	if want := "✅ The poll for the Boss of the Week is posted now"; !slices.Contains(e.problems.messages, want) {
		t.Errorf("admin logs = %q, want them to contain %q", e.problems.messages, want)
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
	if got := e.prepare(t, database.EventTypeBOTW); got.Event.PickedBy != database.PickedByRandom || len(got.PickNotes) == 0 {
		t.Errorf("rollover = picked by %q, note %q, want random with a note", got.Event.PickedBy, got.PickNotes)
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
	wantNote := "The poll is gone, so its votes do not count"
	if got.Event.PickedBy != database.PickedByRandom || !slices.Equal(got.PickNotes, []string{wantNote}) {
		t.Errorf("rollover = picked by %q, note %q, want %q, %q", got.Event.PickedBy, got.PickNotes, database.PickedByRandom, wantNote)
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
		wantNote := "Hydra was chosen, but it is not in the list of bosses any more"
		if got.MetricName != "Zulrah" || got.Event.PickedBy != database.PickedByRandom || !slices.Equal(got.PickNotes, []string{wantNote}) {
			t.Errorf("next event = %q picked by %q, note %q, want %q, %q, %q",
				got.MetricName, got.Event.PickedBy, got.PickNotes, "Zulrah", database.PickedByRandom, wantNote)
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
			if _, _, err := e.votes.ForceNext(t.Context(), "g1", tt.eventType, tt.forced); err != nil {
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
		if _, _, err := e.votes.ForceNext(ctx, "g1", database.EventTypeBOTW, name); err != nil {
			t.Fatalf("ForceNext(%q): %v", name, err)
		}
	}
	wantForced := func(when, name string) {
		t.Helper()
		if got := e.prepare(t, database.EventTypeBOTW); got.MetricName != name || got.Event.PickedBy != database.PickedByAdmin || len(got.PickNotes) != 0 {
			t.Errorf("forced %s: next event = %q picked by %q, note %q, want %s by an admin", when, got.MetricName, got.Event.PickedBy, got.PickNotes, name)
		}
	}

	e.votes.OpenPolls(ctx, friday)
	force("Hydra")
	wantForced("during the poll", "Hydra")
	for _, p := range e.board.posted {
		e.board.states[p.question] = &PollState{Final: true, Votes: []int{7, 0}}
	}
	e.votes.ClosePolls(ctx, sunday, 0)
	force("Zulrah")
	wantForced("after the poll", "Zulrah")

	if _, _, err := e.votes.ForceNext(ctx, "g1", database.EventTypeBOTW, "Bob"); !errors.Is(err, ErrMetricNotInPool) {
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
	if _, _, err := e.votes.ForceNext(ctx, "g1", database.EventTypeBOTW, "Hydra"); err == nil {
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

func (e *voteEnv) removeUsedPolls(t *testing.T, now time.Time) []string {
	t.Helper()
	e.board.removed = nil
	e.votes.RemoveUsedPolls(t.Context(), now)
	return e.board.removed
}

// changeWeek ends the running events and starts the next ones on sunday.
func (e *voteEnv) changeWeek(t *testing.T) {
	t.Helper()
	for eventType, metric := range map[database.EventType]string{database.EventTypeBOTW: "Hydra", database.EventTypeSOTW: "Mining"} {
		event, err := e.store.ActiveEvent(t.Context(), "g1", eventType)
		if err != nil {
			t.Fatalf("ActiveEvent: %v", err)
		}
		if err := e.store.DeactivateEvent(t.Context(), event.ID); err != nil {
			t.Fatalf("DeactivateEvent: %v", err)
		}
		e.addEvent(t, eventType, metric, sunday, true)
	}
}

func (e *voteEnv) closedPolls(t *testing.T) {
	t.Helper()
	e.votes.OpenPolls(t.Context(), friday)
	for _, p := range e.board.posted {
		e.board.states[p.question] = &PollState{Final: true, Votes: []int{1, 0}}
	}
	e.votes.ClosePolls(t.Context(), sunday, 0)
}

func TestPollsStayUntilTheWeekChangeIsDone(t *testing.T) {
	e := newVoteEnv(t)
	unused := func() int {
		t.Helper()
		channels, err := e.votes.UnusedPollChannels(t.Context(), "g1")
		if err != nil {
			t.Fatalf("UnusedPollChannels: %v", err)
		}
		return len(channels)
	}
	e.votes.OpenPolls(t.Context(), friday)
	if unused() != 2 {
		t.Error("open polls do not count as unused")
	}
	e.closedPolls(t)
	if removed := e.removeUsedPolls(t, sunday); len(removed) != 0 || unused() != 2 {
		t.Errorf("removed %q before the week change, want nothing", removed)
	}
	e.changeWeek(t)
	if unused() != 0 {
		t.Error("used polls still count as unused")
	}
	e.board.resultPosted = true
	if removed := e.removeUsedPolls(t, sunday); len(removed) != 2 {
		t.Errorf("removed %q, want both polls", removed)
	}
	if removed := e.removeUsedPolls(t, sunday); len(removed) != 0 {
		t.Errorf("removed %q again", removed)
	}
	if p := e.poll(t, database.EventTypeBOTW); p.RepeatVotes != 1 || p.Status != database.MetricPollClosed {
		t.Errorf("poll = %+v, want its vote kept", p)
	}
}

// Discord posts the result message on its own time.
func TestRemovePollsWaitsForTheResultMessage(t *testing.T) {
	e := newVoteEnv(t)
	e.closedPolls(t)
	e.changeWeek(t)
	for _, tt := range []struct {
		after  time.Duration
		posted bool
		want   int
	}{{0, false, 2}, {time.Minute, true, 2}, {2 * time.Minute, true, 0}} {
		e.board.resultPosted = tt.posted
		if removed := e.removeUsedPolls(t, sunday.Add(tt.after)); len(removed) != tt.want {
			t.Errorf("after %v: tried to remove %q, want %d", tt.after, removed, tt.want)
		}
	}
}

func TestRemovePollsGivesUpOnTheResultMessage(t *testing.T) {
	e := newVoteEnv(t)
	e.closedPolls(t)
	e.changeWeek(t)
	for _, want := range []int{2, 0} {
		if removed := e.removeUsedPolls(t, sunday.Add(pollResultMessageWait)); len(removed) != want {
			t.Errorf("tried to remove %q, want %d", removed, want)
		}
	}
}

func TestRefusedPollRemovalIsReportedOnce(t *testing.T) {
	e := newVoteEnv(t)
	e.closedPolls(t)
	e.changeWeek(t)
	e.board.removeErr = errors.New("timeout")
	e.removeUsedPolls(t, sunday)
	if len(e.problems.messages) != 0 {
		t.Errorf("admins read %q about a problem that may pass", e.problems.messages)
	}
	e.board.removeErr = fmt.Errorf("%w: Missing Permissions", ErrPollRemovalRefused)
	e.removeUsedPolls(t, sunday)
	e.removeUsedPolls(t, sunday)
	if len(e.problems.messages) != 2 || !strings.Contains(e.problems.messages[0], "The old poll for the Boss of the Week or the message about its result could not be deleted: refused by Discord: Missing Permissions") {
		t.Errorf("admins read %q, want one message per poll", e.problems.messages)
	}
}

func TestLatePollResultIsReportedAndSolved(t *testing.T) {
	e := newVoteEnv(t)
	e.votes.OpenPolls(t.Context(), friday)
	e.board.stateErr = errors.New("no answer from Discord")
	e.votes.ClosePolls(t.Context(), sunday.Add(time.Minute), 0)
	e.votes.ClosePolls(t.Context(), sunday.Add(pollResultLate), time.Millisecond) // during a week change
	if len(e.problems.messages) != 0 {
		t.Errorf("admins read %q too early", e.problems.messages)
	}
	e.votes.ClosePolls(t.Context(), sunday.Add(pollResultLate), 0)
	if len(e.problems.messages) != 2 || !strings.Contains(e.problems.messages[0], "The votes for the Boss of the Week could not be read: no answer from Discord. The bot keeps trying.") {
		t.Fatalf("admins read %q, want one message per poll", e.problems.messages)
	}
	e.board.stateErr = nil
	e.closedPolls(t)
	e.changeWeek(t)
	e.removeUsedPolls(t, sunday.Add(time.Hour))
	if len(e.problems.messages) != 4 || !strings.HasPrefix(e.problems.messages[2], "✅") {
		t.Errorf("admins read %q, want both solved", e.problems.messages)
	}
}

// The question comes back in the next quarter; the old poll must not count.
func TestPollWithTheQuestionOfAnEarlierQuarter(t *testing.T) {
	e := newVoteEnv(t)
	question := pollQuestion(database.EventTypeBOTW, sunday)
	e.board.posted = []postedPoll{{question: question}}
	old := &database.MetricPoll{GuildID: "g1", Type: database.EventTypeBOTW, ClosesAt: sunday.AddDate(0, 0, -7*13), MessageID: question, Status: database.MetricPollClosed}
	if err := e.store.CreateMetricPoll(t.Context(), old); err != nil {
		t.Fatalf("CreateMetricPoll: %v", err)
	}
	if err := e.store.UpdateMetricPoll(t.Context(), old); err != nil {
		t.Fatalf("UpdateMetricPoll: %v", err)
	}
	e.board.postErr = func(string) error { return errors.New("down") }
	e.votes.OpenPolls(t.Context(), friday)
	e.board.postErr = nil
	e.votes.OpenPolls(t.Context(), friday)
	if len(e.board.posted) != 3 {
		t.Errorf("posted %+v, want two new polls next to the old one", e.board.posted)
	}
}

// A poll that was prepared for the old channel is posted in the channel for
// the vote.
func TestDraftPollMovesToTheVoteChannel(t *testing.T) {
	e := newVoteEnv(t)
	draft := &database.MetricPoll{GuildID: "g1", Type: database.EventTypeBOTW, ClosesAt: sunday, ChannelID: "botw-weekly", Status: database.MetricPollDraft, RepeatMetric: "Vorkath", MysteryMetric: "Hydra"}
	if err := e.store.CreateMetricPoll(t.Context(), draft); err != nil {
		t.Fatalf("CreateMetricPoll: %v", err)
	}
	e.votes.OpenPolls(t.Context(), friday)
	if got := e.poll(t, database.EventTypeBOTW); got.ChannelID != "vote" || e.board.posted[0].channel != "vote" {
		t.Errorf("poll = %+v, posted %+v, want it in the channel for the vote", got, e.board.posted)
	}
}

// force picks what comes after the running week.
func (e *voteEnv) force(t *testing.T, eventType database.EventType, name string) {
	t.Helper()
	if _, _, err := e.votes.ForceNext(t.Context(), "g1", eventType, name); err != nil {
		t.Fatalf("ForceNext(%q): %v", name, err)
	}
}

func TestNoPollForWhatAnAdminPicked(t *testing.T) {
	e := newVoteEnv(t)
	e.force(t, database.EventTypeBOTW, " kraken ")
	for range 2 {
		posted := e.votes.OpenPolls(t.Context(), friday)
		if len(e.board.posted) != 1 || e.board.posted[0].question != "Which skill for week 1?" {
			t.Fatalf("posted = %+v, want only the poll for the skill", e.board.posted)
		}
		if diff := cmp.Diff([]string{"g1"}, posted); diff != "" && posted != nil {
			t.Errorf("OpenPolls() (-want +got):\n%s", diff)
		}
	}
	e.votes.ClosePolls(t.Context(), sunday, 0)
	if got := e.prepare(t, database.EventTypeBOTW); got.MetricName != "Kraken" || got.Event.PickedBy != database.PickedByAdmin || len(got.PickNotes) != 0 {
		t.Errorf("next boss = %q picked by %q, note %q, want Kraken by an admin", got.MetricName, got.Event.PickedBy, got.PickNotes)
	}

	both := newVoteEnv(t)
	both.force(t, database.EventTypeBOTW, "Kraken")
	both.force(t, database.EventTypeSOTW, "Mining")
	if posted := both.votes.OpenPolls(t.Context(), friday); len(posted)+len(both.board.posted) != 0 {
		t.Errorf("posted %+v in %q, want nothing", both.board.posted, posted)
	}

	// The old /start made weeks of 7 days from that moment.
	late := newVoteEnv(t)
	running, err := late.store.ActiveEvent(t.Context(), "g1", database.EventTypeBOTW)
	if err != nil {
		t.Fatal(err)
	}
	if err := late.store.DeactivateEvent(t.Context(), running.ID); err != nil {
		t.Fatal(err)
	}
	late.addEvent(t, database.EventTypeBOTW, "Vorkath", running.StartTime.Add(1500*time.Millisecond), true)
	late.force(t, database.EventTypeBOTW, "Kraken")
	if late.votes.OpenPolls(t.Context(), friday); len(late.board.posted) != 1 || late.board.posted[0].question != "Which skill for week 1?" {
		t.Errorf("posted %+v, want only the poll for the skill", late.board.posted)
	}

	// A pick for the week before does not count any more.
	old := newVoteEnv(t)
	if err := old.store.SaveForcedMetric(t.Context(), &database.ForcedMetric{GuildID: "g1", Type: database.EventTypeBOTW, WeekStart: sunday.AddDate(0, 0, -7), MetricJSONID: "Kraken"}); err != nil {
		t.Fatal(err)
	}
	if old.votes.OpenPolls(t.Context(), friday); len(old.board.posted) != 2 {
		t.Errorf("posted %+v, want both polls", old.board.posted)
	}
}

// The admins never hear that a poll is lost which nobody saw.
func TestPickAfterAPollThatWasNotPosted(t *testing.T) {
	for name, tryAgain := range map[string]bool{"the bot tried again": true, "just before the week ended": false} {
		t.Run(name, func(t *testing.T) {
			e := newVoteEnv(t)
			e.board.postErr = func(string) error { return errors.New("down") }
			e.votes.OpenPolls(t.Context(), friday)
			e.force(t, database.EventTypeBOTW, "Kraken")
			e.force(t, database.EventTypeSOTW, "Mining")
			e.board.postErr = nil
			if tryAgain {
				e.votes.OpenPolls(t.Context(), friday.Add(time.Minute))
			}
			e.votes.ClosePolls(t.Context(), sunday, 0)
			for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
				event, err := e.store.ActiveEvent(t.Context(), "g1", eventType)
				if err != nil {
					t.Fatal(err)
				}
				if err := e.store.DeactivateEvent(t.Context(), event.ID); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				e.votes.RemoveUsedPolls(t.Context(), sunday.Add(time.Minute))
			}
			if len(e.board.posted) != 0 {
				t.Errorf("posted %+v, want nothing", e.board.posted)
			}
			if len(e.problems.messages) != 2 || strings.Contains(strings.Join(e.problems.messages, "\n"), "gone") {
				t.Errorf("admins read %q, want only that the two polls could not be posted", e.problems.messages)
			}
		})
	}
}

// A poll whose answer got lost is on Discord, so the pick is one during the vote.
func TestPickAfterAPollWhoseReplyWasLost(t *testing.T) {
	e := newVoteEnv(t)
	e.board.lostReply = true
	e.votes.OpenPolls(t.Context(), friday)
	e.force(t, database.EventTypeBOTW, "Kraken")
	e.votes.OpenPolls(t.Context(), friday.Add(time.Minute))
	if p := e.poll(t, database.EventTypeBOTW); p.Status != database.MetricPollOpen || len(e.board.posted) != 2 {
		t.Errorf("poll = %+v, posted %+v, want the bot to know its poll", p, e.board.posted)
	}
}

func TestPollQuestionNamesTheWeekOfTheQuarter(t *testing.T) {
	for _, tt := range []struct {
		weekStart time.Time
		want      string
	}{
		{time.Date(2027, 2, 14, 0, 0, 0, 0, time.UTC), "Which boss for week 7?"},
		{Quarter{2027, 2}.Start(), "Which boss for week 1?"},
		{Quarter{2027, 2}.Start().AddDate(0, 0, -7), "Which boss for week 13?"},
	} {
		if got := pollQuestion(database.EventTypeBOTW, tt.weekStart); got != tt.want {
			t.Errorf("pollQuestion(%v) = %q, want %q", tt.weekStart, got, tt.want)
		}
	}
}
