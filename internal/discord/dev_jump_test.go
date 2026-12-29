package discord

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"

	"osrs-events/internal/clock"
	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/devplayers"
	"osrs-events/internal/firebase"
	"osrs-events/internal/osrs"
)

// pollDiscord is a Discord server that runs polls in real time: a poll ends
// when its duration is over or when the bot ends it, and its results are final
// a few seconds later.
type pollDiscord struct {
	mu       sync.Mutex
	polls    []*fakePoll
	replies  []string                           // what the admin sees
	embeds   map[string]*discordgo.MessageEmbed // by path, of edited messages
	dms      int                                // direct message channels opened
	adminLog []string                           // embeds in the log channel

	setup  *fakeServer                                   // if set, answers for channels and messages the bot makes
	rename func(r *http.Request) (*http.Response, error) // if set, answers renames
}

type fakePoll struct {
	question string
	answers  []string
	votes    map[string]int // by the start of the answer
	endsAt   time.Time
	ended    bool // by the bot
}

const resultsDelay = 5 * time.Second

func (d *pollDiscord) RoundTrip(r *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v"+discordgo.APIVersion)
	if d.rename != nil && r.Method == http.MethodPatch && strings.HasPrefix(path, "/channels/category-") && !strings.Contains(path, "/messages/") {
		return d.rename(r)
	}
	if d.setup != nil {
		status, reply := d.setup.answer(r.Method, path, body)
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(reply)), Request: r}, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	reply := d.answer(r.Method, path, body)
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(reply)), Request: r}, nil
}

func (d *pollDiscord) answer(method, path string, body []byte) string {
	var sent struct {
		Content string
		Poll    *discordgo.Poll
		Embeds  []*discordgo.MessageEmbed
		Data    struct{ Content string }
	}
	_ = json.Unmarshal(body, &sent)
	var id int
	switch {
	case path == "/guilds/g1":
		return `{"id":"g1","owner_id":"owner"}`
	case strings.HasPrefix(path, "/guilds/g1/members/"):
		return `{"user":{"id":"user"},"roles":[]}`
	case strings.HasPrefix(path, "/interactions/"):
		d.replies = append(d.replies, sent.Data.Content)
	case strings.HasPrefix(path, "/webhooks/"):
		d.replies = append(d.replies, sent.Content)
	case path == "/users/@me/channels":
		d.dms++
	case strings.HasPrefix(path, "/users/"):
		return fmt.Sprintf(`{"id":%q}`, strings.TrimPrefix(path, "/users/"))
	case method == "PATCH" && len(sent.Embeds) > 0:
		if d.embeds == nil {
			d.embeds = map[string]*discordgo.MessageEmbed{}
		}
		d.embeds[path] = sent.Embeds[0]
	case method == "POST" && path == "/channels/logs/messages":
		for _, embed := range sent.Embeds {
			d.adminLog = append(d.adminLog, embed.Title+" "+embed.Description)
		}
	case method == "POST" && path == "/channels/botw/messages" && sent.Poll != nil:
		poll := &fakePoll{question: sent.Poll.Question.Text, endsAt: time.Now().Add(time.Duration(sent.Poll.Duration) * time.Hour)}
		for _, answer := range sent.Poll.Answers {
			poll.answers = append(poll.answers, answer.Media.Text)
		}
		d.polls = append(d.polls, poll)
		return fmt.Sprintf(`{"id":"%d"}`, len(d.polls)-1)
	case method == "GET" && path == "/channels/botw/messages":
		return `[]`
	case scan(path, "/channels/botw/polls/%d/expire", &id):
		if d.polls[id].endsAt.After(time.Now()) {
			d.polls[id].endsAt, d.polls[id].ended = time.Now(), true
		}
	case scan(path, "/channels/botw/messages/%d", &id):
		return d.polls[id].message()
	}
	return `{}`
}

func scan(path, format string, id *int) bool {
	n, err := fmt.Sscanf(path, format, id)
	return n == 1 && err == nil
}

func (p *fakePoll) message() string {
	poll := discordgo.Poll{Expiry: &p.endsAt, Results: &discordgo.PollResults{Finalized: !time.Now().Before(p.endsAt.Add(resultsDelay))}}
	for i, text := range p.answers {
		poll.Answers = append(poll.Answers, discordgo.PollAnswer{AnswerID: i + 1, Media: &discordgo.PollMedia{Text: text}})
		for start, n := range p.votes {
			if strings.HasPrefix(text, start) {
				poll.Results.AnswerCounts = append(poll.Results.AnswerCounts, &discordgo.PollAnswerCount{ID: i + 1, Count: n})
			}
		}
	}
	message, _ := json.Marshal(map[string]any{"id": "m", "poll": poll})
	return string(message)
}

type fakeMetrics struct{}

func (fakeMetrics) FetchOSRSConfig(context.Context) (*firebase.OSRSConfig, error) {
	config := &firebase.OSRSConfig{}
	for _, name := range []string{"Vorkath", "Zulrah", "Hydra"} {
		config.Bosses = append(config.Bosses, firebase.BossConfig{Name: name, BossesToTrack: []string{name}, PointsPerKC: 1, ThresholdKC: 1})
	}
	for _, name := range []string{"Attack", "Mining", "Fishing"} {
		config.Skills = append(config.Skills, firebase.SkillConfig{Name: name, PointsPerXP: 1, XPThreshold: 1})
	}
	return config, nil
}

// fakeHiscores ranks everyone in everything. onFetch, if set, runs once.
type fakeHiscores struct {
	onFetch func()
	mu      sync.Mutex
	asked   map[string]bool // RSNs

	limiter *osrs.RateLimiter // if set, every request waits for it
	delay   time.Duration     // how long a request takes
	errs    map[string]error  // by RSN
	calls   []string          // RSNs
}

func (h *fakeHiscores) PlayerStats(ctx context.Context, rsn string) (*osrs.PlayerStats, error) {
	if run := h.onFetch; run != nil {
		h.onFetch = nil
		run()
	}
	if h.limiter != nil {
		if err := h.limiter.Wait(ctx); err != nil {
			return nil, err
		}
	}
	select {
	case <-time.After(h.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.asked == nil {
		h.asked = map[string]bool{}
	}
	h.asked[rsn] = true
	h.calls = append(h.calls, rsn)
	if err := h.errs[rsn]; err != nil {
		return nil, err
	}
	stats := &osrs.PlayerStats{Name: rsn}
	for _, name := range []string{"Vorkath", "Zulrah", "Hydra"} {
		stats.Activities = append(stats.Activities, osrs.Activity{Name: name, Score: 50})
	}
	for _, name := range []string{"Attack", "Mining", "Fishing"} {
		stats.Skills = append(stats.Skills, osrs.Skill{Name: name, XP: 5000})
	}
	return stats, nil
}

// devBot is the bot in dev mode with a real store and scheduler.
type devBot struct {
	*Bot
	store    *database.SQLiteStore
	discord  *pollDiscord
	hiscores *fakeHiscores
	clock    string // file with the saved jump
	stop     func()

	pointsStart time.Time
	metrics     competition.OSRSConfigProvider // fakeMetrics if nil
}

// runDevBot runs test in a bubble where time passes instantly, from Wednesday
// 30 December 2026 12:00 UTC.
func runDevBot(t *testing.T, test func(t *testing.T, b *devBot)) {
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)))
		dir := t.TempDir()
		t.Cleanup(func() { _ = clock.NewJumper(filepath.Join(dir, "none")).Restore() })
		store, err := database.NewSQLiteStore(filepath.Join(dir, "dev.db"))
		if err != nil {
			t.Fatalf("NewSQLiteStore: %v", err)
		}
		t.Cleanup(func() { store.Close() })
		if err := store.SaveGuild(t.Context(), &database.Guild{GuildID: "g1", LogChannelID: "logs", BOTWChannelID: "botw"}); err != nil {
			t.Fatalf("SaveGuild: %v", err)
		}
		if err := store.EnsureParticipant(t.Context(), "user", "g1"); err != nil {
			t.Fatalf("EnsureParticipant: %v", err)
		}
		if err := store.SaveAccount(t.Context(), &database.Account{RSN: "Zezima", DiscordUserID: "user", IsActive: true}); err != nil {
			t.Fatalf("SaveAccount: %v", err)
		}
		b := &devBot{store: store, discord: &pollDiscord{}, hiscores: &fakeHiscores{}, clock: filepath.Join(dir, "dev-clock.txt")}
		b.start(t)
		defer func() { b.stop() }()
		test(t, b)
	})
}

// start makes a new bot on the same store and Discord, as after a restart.
func (b *devBot) start(t *testing.T) {
	t.Helper()
	jumper := clock.NewJumper(b.clock)
	if err := jumper.Restore(); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	session, err := discordgo.New("Bot test")
	if err != nil {
		t.Fatalf("discordgo.New: %v", err)
	}
	session.Client = &http.Client{Transport: b.discord}
	session.State.User = &discordgo.User{ID: "bot"}

	if b.metrics == nil {
		b.metrics = fakeMetrics{}
	}
	snapshots := competition.NewSnapshotService(b.store, hiscoresFor(true, b.hiscores, b.metrics))
	points := competition.NewPointsService(b.store, b.pointsStart)
	board := newEventBoard(b.store, points, session)
	running, stopRunning := context.WithCancel(context.Background())
	b.Bot = &Bot{
		running:            running,
		stopRunning:        stopRunning,
		pbBoard:            newPBBoard(b.store, session),
		session:            session,
		devClock:           jumper,
		guildService:       competition.NewGuildService(b.store),
		eventService:       competition.NewEventService(b.store, snapshots, b.metrics),
		voteService:        competition.NewVoteService(b.store, b.metrics, &voteBoard{session}),
		snapshotService:    snapshots,
		pointsService:      points,
		leaderboardService: board,
		initializerService: newGuildInitializer(session, b.store, board, newPBBoard(b.store, session)),
		notifier:           NewSessionNotifier(session),
		initInProgress:     make(map[string]bool),
	}
	b.devPlayers = devplayers.NewService(competition.NewAccountService(b.store, snapshots, board), b.store)
	b.setupCommands()
	sched := b.Scheduler(b.store)
	sched.Start(t.Context())
	b.stop = sched.Stop
}

// command runs a slash command to the end and returns the last reply.
func (b *devBot) command(user, name string, options ...*discordgo.ApplicationCommandInteractionDataOption) string {
	b.beginCommand(user, name, options...)
	b.wg.Wait()
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	return b.discord.replies[len(b.discord.replies)-1]
}

// beginCommand does not wait for the part of the command that runs in the background.
func (b *devBot) beginCommand(user, name string, options ...*discordgo.ApplicationCommandInteractionDataOption) {
	b.handlers[name].Handler(b.session, &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		ID: "i", AppID: "app", Token: "tok", GuildID: "g1", Type: discordgo.InteractionApplicationCommand,
		Member: &discordgo.Member{User: &discordgo.User{ID: user}},
		Data:   discordgo.ApplicationCommandInteractionData{Name: name, Options: options},
	}})
}

func (b *devBot) jump(user, day string) string {
	return b.command(user, "dev-jump", &discordgo.ApplicationCommandInteractionDataOption{
		Name: "to", Type: discordgo.ApplicationCommandOptionString, Value: day})
}

// letSchedulerRun waits for the next minute tick and everything it does.
func letSchedulerRun() {
	time.Sleep(time.Minute + 30*time.Second)
	synctest.Wait()
}

func (b *devBot) event(t *testing.T, eventType database.EventType) *database.Event {
	t.Helper()
	event, err := b.store.ActiveEvent(t.Context(), "g1", eventType)
	if err != nil {
		t.Fatalf("ActiveEvent(%s): %v", eventType, err)
	}
	return event
}

func (b *devBot) wantWeek(t *testing.T, week int, start string, pickedBy database.PickedBy) {
	t.Helper()
	for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
		got := b.event(t, eventType)
		if got.WeekNumber != week || got.StartTime.Format(time.DateTime) != start || got.PickedBy != pickedBy {
			t.Errorf("%s = week %d from %v picked by %q, want week %d from %s picked by %q", eventType, got.WeekNumber, got.StartTime, got.PickedBy, week, start, pickedBy)
		}
	}
}

func wantContains(t *testing.T, what, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("%s = %q, want it to contain %q", what, got, want)
		}
	}
}

func TestDevJumpPlaysAWholeRound(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		wantContains(t, "/start reply", b.command("owner", "start"), "Competitions Started")
		first := map[database.EventType]string{
			database.EventTypeBOTW: b.event(t, database.EventTypeBOTW).MetricJSONID,
			database.EventTypeSOTW: b.event(t, database.EventTypeSOTW).MetricJSONID,
		}
		letSchedulerRun()
		if n := len(b.discord.polls); n != 0 {
			t.Fatalf("%d polls on Wednesday, want none", n)
		}

		wantContains(t, "Friday reply", b.jump("owner", "friday"), "Friday 1 January 2027 00:00 UTC", "polls for the next week open")
		letSchedulerRun()
		if n := len(b.discord.polls); n != 2 {
			t.Fatalf("%d polls on Friday, want 2", n)
		}
		for _, poll := range b.discord.polls {
			poll.votes = map[string]int{"Run it back": 3, "Mystery pick": 1}
		}

		wantContains(t, "Sunday reply", b.jump("owner", "sunday"), "Sunday 3 January 2027 00:00 UTC", "new week starts")
		letSchedulerRun()
		for _, poll := range b.discord.polls {
			if !poll.ended {
				t.Errorf("poll %q was not ended on Discord", poll.question)
			}
		}
		b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByRepeat)
		for eventType, metric := range first {
			if got := b.event(t, eventType).MetricJSONID; got != metric {
				t.Errorf("%s = %s, want the winner %s", eventType, got, metric)
			}
		}

		log := strings.Join(b.discord.adminLog, "\n")
		wantContains(t, "log channel", log, "<@owner> moved the bot's clock to **Friday 1 January 2027 00:00 UTC**",
			"<@owner> moved the bot's clock to **Sunday 3 January 2027 00:00 UTC**", "Weekly Rollover Complete")
	})
}

func TestDevJumpFromFridayToFridayEndsTheWeekFirst(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.jump("owner", "friday")
		letSchedulerRun()
		wantContains(t, "reply", b.jump("owner", "friday"), "Friday 8 January 2027", "running week ends", "Then the polls")
		letSchedulerRun()
		b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByMystery) // the first polls had no votes
		if n := len(b.discord.polls); n != 4 {
			t.Fatalf("%d polls after the second Friday, want 4", n)
		}
		wantContains(t, "last poll", b.discord.polls[3].question, "10 January 2027")
		if b.discord.polls[3].ended {
			t.Error("the new poll is closed already")
		}
	})
}

func TestDevJumpToSundayWithoutPollsDrawsAtRandom(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.jump("owner", "sunday")
		letSchedulerRun()
		b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByRandom)
	})
}

func TestDevJumpSurvivesARestart(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.jump("owner", "friday")
		letSchedulerRun()
		b.stop()
		b.start(t)
		if got := clock.Now().Format(time.DateTime); got != "2027-01-01 00:01:30" {
			t.Errorf("after the restart it is %s, want 2027-01-01 00:01:30", got)
		}
		b.jump("owner", "sunday")
		letSchedulerRun()
		b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByMystery)
	})
}

func TestDevJumpDuringARollover(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.jump("owner", "sunday")
		b.hiscores.onFetch = func() {
			if _, err := b.devClock.JumpTo(time.Sunday); err != nil {
				t.Errorf("JumpTo: %v", err)
			}
		}
		letSchedulerRun()
		b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByRandom)
		letSchedulerRun() // the next tick catches up with the second jump
		b.wantWeek(t, 3, "2027-01-10 00:00:00", database.PickedByRandom)
	})
}

func TestDevJumpWithoutARunningWeek(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		wantContains(t, "reply", b.jump("owner", "friday"), "Friday 1 January 2027", "No week is running", "/start")
		letSchedulerRun()
		if n := len(b.discord.polls); n != 0 {
			t.Errorf("%d polls without a running week, want none", n)
		}
	})
}

func TestDevJumpIsAdminOnly(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		if perms := b.handlers["dev-jump"].Definition.DefaultMemberPermissions; perms == nil || *perms != discordgo.PermissionAdministrator {
			t.Error("/dev-jump is not limited to administrators")
		}
		wantContains(t, "reply", b.jump("user", "friday"), "you must be an administrator")
		if !clock.Now().Equal(time.Now()) {
			t.Error("the clock jumped for a member who is not an admin")
		}
	})
}

func TestNoDevCommandsOutsideDevMode(t *testing.T) {
	for _, devClock := range []*clock.Jumper{nil, clock.NewJumper(filepath.Join(t.TempDir(), "clock"))} {
		b, err := New("token", newBoardStore(t), nil, nil, nil, devClock, time.Time{})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		for _, name := range []string{"dev-jump", "dev-players"} {
			if _, ok := b.handlers[name]; ok != (devClock != nil) {
				t.Errorf("/%s exists = %v with dev mode = %v", name, ok, devClock != nil)
			}
		}
	}

	real := &fakeHiscores{}
	if got := hiscoresFor(false, real, fakeMetrics{}); got != competition.Hiscores(real) {
		t.Errorf("outside dev mode the bot asks %T, want only the real hiscores", got)
	}
}
