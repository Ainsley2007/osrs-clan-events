package discord

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
	"osrs-events/internal/donation"
)

// fakeNames maps Discord user IDs to usernames; other IDs are unknown.
type fakeNames map[string]string

func (f fakeNames) UserName(id string) (string, error) {
	if name, ok := f[id]; ok {
		return name, nil
	}
	return "", errors.New("unknown user")
}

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
	}
	if err := store.CreateEvent(ctx, event); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	addMember(t, store, "u-multi", event.ID, map[string]int64{"Main": 30, "Alt": 20, "Shrunk": -40}) // 50 KC, 100 pts; a drop counts as 0
	addMember(t, store, "u-tie-b", event.ID, map[string]int64{"Bee": 15})                            // 30 pts
	addMember(t, store, "u-tie-a", event.ID, map[string]int64{"Ay": 15})                             // 30 pts
	addMember(t, store, "u-low", event.ID, map[string]int64{"Low": 9})                               // below threshold
	addMember(t, store, "u-down", event.ID, map[string]int64{"Down": -5})                            // negative counts as 0

	board := &eventBoard{store: store, names: fakeNames{"u-multi": "multi", "u-tie-a": "alice", "u-tie-b": "bob"}}
	embed, err := board.buildWeeklyLeaderboardEmbed(ctx, event)
	if err != nil {
		t.Fatalf("buildWeeklyLeaderboardEmbed: %v", err)
	}

	want := "**Boss:** Vardorvis + Duke Sucellus\n" +
		"**Threshold KC:** 10\n" +
		"**Points/KC:** 2\n" +
		"**Time left:** 2h 0m left\n\n" +
		"**Current Rankings:**\n\n" +
		"🥇 <@u-multi> - points: `100` (*50 KC*)\n" +
		"\u2003• *Main: 30 KC*\n" +
		"\u2003• *Alt: 20 KC*\n\n" +
		"🥈 <@u-tie-a> - points: `30`\n" + // ties sorted by username
		"\u2003• *Ay: 15 KC*\n\n" +
		"🥈 <@u-tie-b> - points: `30`\n" +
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
	embed, err := (&eventBoard{store: store, names: fakeNames{}}).buildWeeklyLeaderboardEmbed(t.Context(), event)
	if err != nil {
		t.Fatalf("buildWeeklyLeaderboardEmbed: %v", err)
	}
	want := "**Skill:** Mining\n**XP Threshold:** 50,000\n**Points/XP:** 0.001\n**Time left:** Ended\n\nNo participants above threshold yet."
	if diff := cmp.Diff(want, embed.Description); diff != "" {
		t.Errorf("weekly SOTW leaderboard mismatch (-want +got):\n%s", diff)
	}
}

func TestBuildOverallLeaderboardEmbed(t *testing.T) {
	ctx := t.Context()
	store := newBoardStore(t)
	for user, points := range map[string]int{"u1": 1500, "u2": 40, "u3": 0, "u4": -12} {
		if err := store.EnsureParticipant(ctx, user, "g1"); err != nil {
			t.Fatalf("EnsureParticipant: %v", err)
		}
		if err := store.UpdateParticipantPoints(ctx, []*database.ParticipantPointUpdate{{DiscordUserID: user, GuildID: "g1", BOTWPoints: points}}); err != nil {
			t.Fatalf("UpdateParticipantPoints: %v", err)
		}
	}

	embed, err := (&eventBoard{store: store, names: fakeNames{}}).buildOverallLeaderboardEmbed(ctx, "g1", database.EventTypeBOTW)
	if err != nil {
		t.Fatalf("buildOverallLeaderboardEmbed: %v", err)
	}
	// Participants with 0 points are left out; negative totals are shown.
	want := "**All-Time Rankings**\n\n" +
		"🥇 <@u1> - points: `1,500`\n\n" +
		"🥈 <@u2> - points: `40`\n\n" +
		"🥉 <@u4> - points: `-12`\n"
	if diff := cmp.Diff(want, embed.Description); diff != "" {
		t.Errorf("overall leaderboard mismatch (-want +got):\n%s", diff)
	}

	embed, err = (&eventBoard{store: store, names: fakeNames{}}).buildOverallLeaderboardEmbed(ctx, "g1", database.EventTypeSOTW)
	if err != nil {
		t.Fatalf("buildOverallLeaderboardEmbed(SOTW): %v", err)
	}
	if want := "**All-Time Rankings**\n\nNo participants yet."; embed.Description != want {
		t.Errorf("empty SOTW overall leaderboard = %q, want %q", embed.Description, want)
	}
}

func TestBuildDonationLeaderboardEmbed(t *testing.T) {
	ctx := t.Context()
	store := newBoardStore(t)
	for _, d := range []struct {
		user   string
		amount int64
	}{{"u1", 5_000_000}, {"u2", 12_500_000}, {"u1", 2_000_000}} {
		if err := store.SaveDonation(ctx, &database.Donation{GuildID: "g1", DiscordUserID: d.user, Amount: d.amount, CreatedAt: time.Now().UTC(), CreatedBy: "admin"}); err != nil {
			t.Fatalf("SaveDonation: %v", err)
		}
	}
	if err := store.SaveDonationSpending(ctx, &database.DonationSpending{GuildID: "g1", Amount: 4_000_000, Description: "prizes", CreatedAt: time.Now().UTC(), CreatedBy: "admin"}); err != nil {
		t.Fatalf("SaveDonationSpending: %v", err)
	}
	board := &donationBoard{donations: donation.NewService(store, fakeNames{})}

	embed, err := board.buildDonationLeaderboardEmbed(ctx, "g1")
	if err != nil {
		t.Fatalf("buildDonationLeaderboardEmbed: %v", err)
	}
	want := "**Summary:**\n" +
		"Total Contributed to Fund: `19.5m`\n" +
		"Total Spent from Fund: `4m`\n" +
		"Available Fund: `15.5m`\n\n" +
		"**Top Donators:**\n\n" +
		"🥇 <@u2> - `12.5m`\n\n" +
		"🥈 <@u1> - `7m`\n"
	if diff := cmp.Diff(want, embed.Description); diff != "" {
		t.Errorf("donation leaderboard mismatch (-want +got):\n%s", diff)
	}
}

// Compile-time check: the session-backed namer satisfies userNamer.
var _ userNamer = sessionUserNames{}
