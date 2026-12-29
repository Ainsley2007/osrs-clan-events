package discord

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
)

func newBoardStore(t *testing.T) *database.SQLiteStore {
	t.Helper()
	store, err := database.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.SaveGuild(t.Context(), &database.Guild{GuildID: "g1"}); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}
	return store
}

// addMember adds a participant with one account per gain and snapshots
// each account in eventID with that gain.
func addMember(t *testing.T, store *database.SQLiteStore, userID string, eventID int64, gains map[string]int64) {
	t.Helper()
	ctx := t.Context()
	if err := store.EnsureParticipant(ctx, userID, "g1"); err != nil {
		t.Fatalf("EnsureParticipant: %v", err)
	}
	for rsn, gain := range gains {
		acc := &database.Account{RSN: rsn, DiscordUserID: userID, IsActive: true}
		if err := store.SaveAccount(ctx, acc); err != nil {
			t.Fatalf("SaveAccount: %v", err)
		}
		if err := store.CreateSnapshot(ctx, &database.Snapshot{EventID: eventID, AccountID: acc.ID, StartValue: 1000, CurrentValue: 1000 + gain}); err != nil {
			t.Fatalf("CreateSnapshot: %v", err)
		}
	}
}

func TestBuildWeeklyLeaderboardEmbed(t *testing.T) {
	ctx := t.Context()
	store := newBoardStore(t)
	now := time.Now().UTC()
	event := &database.Event{
		GuildID: "g1", Type: database.EventTypeBOTW, WeekNumber: 3, MetricJSONID: "DT2",
		BossesToTrack: `["Vardorvis","Duke Sucellus"]`, StartTime: now.Add(-time.Hour),
		EndTime: now.Add(2*time.Hour + 30*time.Second), IsActive: true, PointsPerKC: 2, ThresholdKC: 10,
		PickedBy: database.PickedByMystery,
	}
	if err := store.CreateEvent(ctx, event); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	addMember(t, store, "u-multi", event.ID, map[string]int64{"Main": 30, "Alt": 20, "Shrunk": -40}) // 50 KC; a drop counts as 0
	addMember(t, store, "u-tie-b", event.ID, map[string]int64{"Bee": 15})                            // shares place 2
	addMember(t, store, "u-tie-a", event.ID, map[string]int64{"Ay": 15})                             // shares place 2
	addMember(t, store, "u-low", event.ID, map[string]int64{"Low": 9})                               // below threshold
	addMember(t, store, "u-down", event.ID, map[string]int64{"Down": -5})                            // negative counts as 0

	board := newTestBoard(store, now.AddDate(0, 0, -30))
	embed, err := board.buildWeeklyLeaderboardEmbed(ctx, event)
	if err != nil {
		t.Fatalf("buildWeeklyLeaderboardEmbed: %v", err)
	}

	want := "**Boss:** Vardorvis + Duke Sucellus\n" +
		"**Picked by:** 🗳️ Vote - Mystery pick, which was **DT2**!\n" +
		"**Threshold KC:** 10\n" +
		"**Time left:** 2h 0m left\n\n" +
		"**Current Rankings:**\n\n" +
		"🥇 <@u-multi> - points: `8,000` (*50 KC*)\n" +
		"\u2003• *Main: 30 KC*\n" +
		"\u2003• *Alt: 20 KC*\n\n" +
		"🥈 <@u-tie-a> - points: `7,000`\n" + // ties sorted by Discord ID
		"\u2003• *Ay: 15 KC*\n\n" +
		"🥈 <@u-tie-b> - points: `7,000`\n" +
		"\u2003• *Bee: 15 KC*\n"
	// Account order within a member follows the snapshot rows; normalize it.
	got := strings.Replace(embed.Description, "\u2003• *Alt: 20 KC*\n\u2003• *Main: 30 KC*\n", "\u2003• *Main: 30 KC*\n\u2003• *Alt: 20 KC*\n", 1)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("weekly leaderboard mismatch (-want +got):\n%s", diff)
	}
	if embed.Title != "🎯 Boss of the Week - Weekly Leaderboard" {
		t.Errorf("Title = %q", embed.Title)
	}
}

func TestBuildWeeklyLeaderboardEmbedSOTWEmpty(t *testing.T) {
	store := newBoardStore(t)
	event := &database.Event{
		GuildID: "g1", Type: database.EventTypeSOTW, MetricJSONID: "Mining",
		StartTime: time.Now().UTC().Add(-time.Hour), EndTime: time.Now().UTC().Add(-time.Minute),
		IsActive: true, PointsPerXP: 0.001, XPThreshold: 50000,
	}
	if err := store.CreateEvent(t.Context(), event); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	embed, err := newTestBoard(store, time.Time{}).buildWeeklyLeaderboardEmbed(t.Context(), event)
	if err != nil {
		t.Fatalf("buildWeeklyLeaderboardEmbed: %v", err)
	}
	want := "**Skill:** Mining\n**XP Threshold:** 50,000\nPoints start later.\n**Time left:** Ended\n\nNo participants above threshold yet."
	if diff := cmp.Diff(want, embed.Description); diff != "" {
		t.Errorf("weekly SOTW leaderboard mismatch (-want +got):\n%s", diff)
	}
}

func newTestBoard(store *database.SQLiteStore, pointsStart time.Time) *eventBoard {
	return newEventBoard(store, competition.NewPointsService(store, pointsStart), nil)
}

func TestWeeklyBoardWithoutPoints(t *testing.T) {
	ctx := t.Context()
	store := newBoardStore(t)
	event := &database.Event{
		GuildID: "g1", Type: database.EventTypeSOTW, MetricJSONID: "Mining", XPThreshold: 100, PointsPerXP: 0.5,
		StartTime: time.Date(2027, 2, 3, 0, 0, 0, 0, time.UTC), EndTime: time.Now().Add(-time.Minute), IsActive: true,
	}
	if err := store.CreateEvent(ctx, event); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	addMember(t, store, "u1", event.ID, map[string]int64{"Main": 150})
	start := time.Date(2027, 2, 7, 0, 0, 0, 0, time.UTC)
	description := func(points time.Time) string {
		t.Helper()
		embed, err := newTestBoard(store, points).buildWeeklyLeaderboardEmbed(ctx, event)
		if err != nil {
			t.Fatalf("buildWeeklyLeaderboardEmbed: %v", err)
		}
		return embed.Description
	}

	const board = "**Skill:** Mining\n**XP Threshold:** 100\n%s**Time left:** Ended\n\n**Current Rankings:**\n\n🥇 <@u1>%s\n\u2003• *Main: 150 XP*\n"
	if diff := cmp.Diff(fmt.Sprintf(board, "Points start on Sunday 7 February 2027.\n", ""), description(start)); diff != "" {
		t.Errorf("board before the start (-want +got):\n%s", diff)
	}
	start = start.AddDate(0, 0, -7)
	if diff := cmp.Diff(fmt.Sprintf(board, "", " - points: `3,500`"), description(start)); diff != "" {
		t.Errorf("board of a week that pays (-want +got):\n%s", diff)
	}
	if _, err := competition.NewPointsService(store, start).PayWeek(ctx, event); err != nil {
		t.Fatalf("PayWeek: %v", err)
	}
	if diff := cmp.Diff(fmt.Sprintf(board, "The points of this week are already paid.\n", ""), description(start)); diff != "" {
		t.Errorf("board of a week that was paid (-want +got):\n%s", diff)
	}
}

func TestQuarterBoard(t *testing.T) {
	ctx := t.Context()
	store := newBoardStore(t)
	quarter := competition.QuarterOf(time.Now())
	title := fmt.Sprintf("🎯 Quarter %d", quarter.Number)
	want := func(name string, start time.Time, description string) {
		t.Helper()
		embed, err := newTestBoard(store, start).buildQuarterEmbed(ctx, "g1")
		if err != nil {
			t.Fatalf("buildQuarterEmbed: %v", err)
		}
		if embed.Title != title {
			t.Errorf("%s: title = %q, want %q", name, embed.Title, title)
		}
		if diff := cmp.Diff(description, embed.Description); diff != "" {
			t.Errorf("%s (-want +got):\n%s", name, diff)
		}
	}
	started := time.Now().AddDate(0, 0, -1)
	pay := func(user string, amount int, quarter string) {
		t.Helper()
		if err := store.SaveParticipant(ctx, &database.Participant{DiscordUserID: user, GuildID: "g1", TotalPointsBOTW: 999}); err != nil {
			t.Fatalf("SaveParticipant: %v", err)
		}
		if err := store.SavePointPayout(ctx, &database.PointPayout{GuildID: "g1", DiscordUserID: user, Source: database.PointSourceCorrection, Amount: amount, Quarter: quarter}); err != nil {
			t.Fatalf("SavePointPayout: %v", err)
		}
	}

	pay("u1", 70000, "2001-Q1") // another quarter, and old totals, do not show
	want("no start", time.Time{}, "Points start later.")
	want("before the start", time.Date(2099, 2, 1, 0, 0, 0, 0, time.UTC), "Points start on Sunday 1 February 2099.")
	want("empty", started, "Nobody has points in this quarter yet.")

	for user, amount := range map[string]int{"u1": 1500, "u2": 40, "u3": 40, "u4": -12} {
		pay(user, amount, quarter.String())
	}
	pay("u5", 0, quarter.String())
	board := "**Current Rankings**\n\n🥇 <@u1> - points: `1,500`\n\n🥈 <@u2> - points: `40`\n\n🥈 <@u3> - points: `40`\n\n**4.** <@u4> - points: `-12`\n"
	want("filled", started, board)

	for i := range 9 {
		pay(fmt.Sprintf("x%d", i), 9000, quarter.String())
	}
	embed, err := newTestBoard(store, started).buildQuarterEmbed(ctx, "g1")
	if err != nil {
		t.Fatalf("buildQuarterEmbed: %v", err)
	}
	if got := strings.Count(embed.Description, "<@"); got != 10 || !strings.HasSuffix(embed.Description, "**10.** <@u1> - points: `1,500`\n\n... and 3 more") {
		t.Errorf("full board shows %d members, want the top 10:\n%s", got, embed.Description)
	}
}

func TestSOTWOverallPointsToTheQuarterBoard(t *testing.T) {
	embed := buildSOTWOverallEmbed(&database.Guild{BOTWOverallChannelID: "123"})
	if want := "Boss and Skill points count together now. See the leaderboard in <#123>."; embed.Description != want {
		t.Errorf("Description = %q, want %q", embed.Description, want)
	}
}
