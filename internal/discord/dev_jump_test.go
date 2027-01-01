package discord

import (
	"context"
	"errors"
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
	"osrs-events/internal/pb"
	"osrs-events/internal/proofstorage"
	"osrs-events/internal/splits"
)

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

// screenshot is the link of every attachment to a command.
const screenshot = "https://cdn.example/shot.png"

// devBot is the bot in dev mode with a real store and scheduler.
type devBot struct {
	*Bot
	store    *database.SQLiteStore
	discord  *fakeDiscord
	hiscores *fakeHiscores
	clock    string // file with the saved jump
	stop     func()

	pointsStart time.Time
	metrics     competition.OSRSConfigProvider // fakeMetrics if nil
	proofStore  proofstorage.Store             // OriginalLinks if nil
}

// runDevBot runs test in a bubble where time passes instantly, from Wednesday
// 30 December 2026 12:00 UTC.
func runDevBot(t *testing.T, test func(t *testing.T, b *devBot)) {
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)))
		dir := t.TempDir()
		t.Cleanup(func() { _ = clock.NewJumper(filepath.Join(dir, "none")).Restore() })
		store, err := database.NewSQLiteStore(filepath.Join(dir, "dev.db") + "?_pragma=synchronous(0)")
		if err != nil {
			t.Fatalf("NewSQLiteStore: %v", err)
		}
		t.Cleanup(func() { store.Close() })
		if err := store.SaveGuild(t.Context(), &database.Guild{GuildID: "g1", LogChannelID: "logs", IntervalDay: "Sunday", IntervalTime: "22:00"}); err != nil {
			t.Fatalf("SaveGuild: %v", err)
		}
		if err := store.EnsureParticipant(t.Context(), "user", "g1"); err != nil {
			t.Fatalf("EnsureParticipant: %v", err)
		}
		if err := store.SaveAccount(t.Context(), &database.Account{RSN: "Zezima", DiscordUserID: "user", IsActive: true}); err != nil {
			t.Fatalf("SaveAccount: %v", err)
		}
		b := &devBot{store: store, discord: newFakeDiscord(), hiscores: &fakeHiscores{}, clock: filepath.Join(dir, "dev-clock.txt")}
		b.discord.join("", "user", "owner")
		b.discord.join("bot", "bot")
		b.start(t)
		defer func() { b.stop() }()
		test(t, b)
	})
}

// start makes a new bot on the same store and Discord, as after a restart.
func (b *devBot) start(t *testing.T) {
	t.Helper()
	b.build(t)
	b.run(t)
}

// run starts the scheduler of a bot that build made.
func (b *devBot) run(t *testing.T) {
	sched := b.Scheduler(b.store)
	sched.Start(t.Context())
	pbBoard, board, icons := b.pbBoard, b.leaderboardService, b.ranks.icons
	b.stop = func() {
		sched.Stop()
		pbBoard.stop()
		board.stop()
		icons.stop()
	}
}

// build makes a bot whose scheduler does not run.
func (b *devBot) build(t *testing.T) {
	t.Helper()
	jumper := clock.NewJumper(b.clock)
	if err := jumper.Restore(); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	session, err := discordgo.New("Bot test")
	if err != nil {
		t.Fatalf("discordgo.New: %v", err)
	}
	session.Client = &http.Client{Transport: b.discord, Timeout: 20 * time.Second} // as in discordgo.New
	session.State.User = &discordgo.User{ID: "bot"}
	if err := b.discord.connect(session.State); err != nil {
		t.Fatalf("connect: %v", err)
	}

	if b.metrics == nil {
		b.metrics = fakeMetrics{}
	}
	if b.proofStore == nil {
		b.proofStore = proofstorage.OriginalLinks{}
	}
	snapshots := competition.NewSnapshotService(b.store, hiscoresFor(true, b.hiscores, b.metrics))
	points := competition.NewPointsService(b.store, b.pointsStart)
	api := api{session: session}
	problems := newProblemLog(b.store, api)
	board := newEventBoard(b.store, points, api, problems, b.metrics)
	members := newMemberKeeper(b.store, api, board.refreshSoon)
	votes := competition.NewVoteService(b.store, b.metrics, &voteBoard{api: api}, problems)
	pbBoard := newPBBoard(b.store, api, problems)
	running, stopRunning := context.WithCancel(context.Background())
	b.Bot = &Bot{
		running:            running,
		stopRunning:        stopRunning,
		pbBoard:            pbBoard,
		pbService:          pb.NewService(b.store, b.proofStore, pbBoard),
		splitService:       splits.NewService(b.store, b.proofStore, pbBoard),
		reviewLocks:        newGuildLocks(),
		turns:              newGuildLocks(),
		session:            session,
		devClock:           jumper,
		guildService:       competition.NewGuildService(b.store),
		accountService:     competition.NewAccountService(b.store, snapshots, members.hasLeft),
		eventService:       competition.NewEventService(b.store, snapshots, b.metrics),
		voteService:        votes,
		snapshotService:    snapshots,
		pointsService:      points,
		leaderboardService: board,
		initializer:        newGuildInitializer(api, b.store, board, pbBoard, votes, problems),
		api:                api,
		problems:           problems,
		members:            members,
		ranks:              newRankKeeper(b.store, api, problems, members),
		notifier:           NewSessionNotifier(api),
		initInProgress:     make(map[string]bool),
	}
	b.proofReminder = &proofReminder{bot: b.Bot, store: b.store, problems: problems}
	b.devPlayers = devplayers.NewService(b.accountService, b.store)
	b.setupCommands()
	b.stop = func() {}
}

// command runs a slash command to the end and returns the last reply.
func (b *devBot) command(user, name string, options ...*discordgo.ApplicationCommandInteractionDataOption) string {
	b.beginCommand(user, name, options...)
	b.wg.Wait()
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	if len(b.discord.replies) == 0 {
		return "" // only a window
	}
	return b.discord.replies[len(b.discord.replies)-1]
}

// beginCommand does not wait for the part of the command that runs in the background.
func (b *devBot) beginCommand(user, name string, options ...*discordgo.ApplicationCommandInteractionDataOption) {
	b.interactionCreate(b.session, &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		ID: "i", AppID: "app", Token: "tok", GuildID: "g1", Type: discordgo.InteractionApplicationCommand,
		Member: b.discord.clicker(user),
		Data: discordgo.ApplicationCommandInteractionData{Name: name, Options: options, Resolved: &discordgo.ApplicationCommandInteractionDataResolved{
			Attachments: map[string]*discordgo.MessageAttachment{"shot": {URL: screenshot}, "picture": {URL: screenshot, ContentType: "image/png"}, "video": {URL: screenshot, ContentType: "video/mp4"}},
		}},
	}})
}

// startWeek starts what does not run, without waiting for the scheduler.
func (b *devBot) startWeek(t *testing.T) {
	t.Helper()
	started, err := b.eventService.StartWeek(t.Context(), "g1", new(sync.Mutex))
	var running *competition.WeekRunningError
	switch {
	case err == nil:
		b.problems.WeekStarted(t.Context(), "g1", started)
	case !errors.As(err, &running):
		t.Fatalf("StartWeek: %v", err)
	}
	_ = b.initializer.Publish(t.Context(), "g1", true) // some tests have trouble with Discord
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
		b.startWeek(t)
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
			"<@owner> moved the bot's clock to **Sunday 3 January 2027 00:00 UTC**", "🔄 A new week started")
	})
}

func TestDevJumpFromFridayToFridayEndsTheWeekFirst(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.startWeek(t)
		b.jump("owner", "friday")
		letSchedulerRun()
		wantContains(t, "reply", b.jump("owner", "friday"), "Friday 8 January 2027", "running week ends", "Then the polls")
		letSchedulerRun()
		b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByMystery) // the first polls had no votes
		if n := len(b.discord.polls); n != 4 {
			t.Fatalf("%d polls after the second Friday, want 4", n)
		}
		wantContains(t, "last poll", b.discord.polls[3].question, "Which skill for week 2?")
		if b.discord.polls[3].ended {
			t.Error("the new poll is closed already")
		}
	})
}

func TestDevJumpToSundayWithoutPollsDrawsAtRandom(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.startWeek(t)
		b.jump("owner", "sunday")
		letSchedulerRun()
		b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByRandom)
	})
}

func TestDevJumpSurvivesARestart(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.startWeek(t)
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
		b.startWeek(t)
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
		wantContains(t, "reply", b.jump("owner", "friday"), "Friday 1 January 2027", "No week is running yet. The bot starts one by itself.")
	})
}

func TestDevJumpIsAdminOnly(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		if perms := b.handlers["dev-jump"].Definition.DefaultMemberPermissions; perms == nil || *perms != discordgo.PermissionAdministrator {
			t.Error("/dev-jump is not limited to administrators")
		}
		wantContains(t, "reply", b.jump("user", "friday"), "❌ Only admins can do that")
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
