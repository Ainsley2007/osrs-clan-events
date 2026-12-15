package competition

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
)

// These tests run the services against a real in-memory SQLite store.

func newSQLiteStore(t *testing.T, guildIDs ...string) *database.SQLiteStore {
	t.Helper()
	store, err := database.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	for _, id := range guildIDs {
		if err := store.SaveGuild(t.Context(), &database.Guild{GuildID: id}); err != nil {
			t.Fatalf("SaveGuild(%q): %v", id, err)
		}
	}
	return store
}

// fakeRefresher records the guilds whose leaderboards were refreshed.
type fakeRefresher struct{ guilds []string }

func (f *fakeRefresher) RefreshLeaderboards(_ context.Context, guildID string) {
	f.guilds = append(f.guilds, guildID)
}

func attackXP(xp int64) *osrs.PlayerStats {
	return &osrs.PlayerStats{Skills: []osrs.Skill{{Name: "Attack", XP: xp}}}
}

// activeVorkathEvent stores a running BOTW event that tracks Vorkath.
func activeVorkathEvent(t *testing.T, store *database.SQLiteStore, guildID string, start time.Time) *database.Event {
	t.Helper()
	e := &database.Event{
		GuildID: guildID, Type: database.EventTypeBOTW, WeekNumber: 1, MetricJSONID: "Vorkath",
		BossesToTrack: `["Vorkath"]`, StartTime: start, EndTime: start.Add(7 * 24 * time.Hour),
		IsActive: true, PointsPerKC: 1, ThresholdKC: 50,
	}
	if err := store.CreateEvent(t.Context(), e); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	return e
}

// snapshotValues returns [start, current] of an account's snapshot, or nil if it has none.
func snapshotValues(t *testing.T, store *database.SQLiteStore, eventID, accountID int64) []int64 {
	t.Helper()
	snap, err := store.Snapshot(t.Context(), eventID, accountID)
	if errors.Is(err, database.ErrNotFound) {
		return nil
	}
	if err != nil {
		t.Fatalf("Snapshot(%d, %d): %v", eventID, accountID, err)
	}
	return []int64{snap.StartValue, snap.CurrentValue}
}

func TestAccountServiceLifecycle(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t, "g1")
	now := time.Now().UTC()
	botw := activeVorkathEvent(t, store, "g1", now.Add(-time.Hour))
	futureSOTW := &database.Event{
		GuildID: "g1", Type: database.EventTypeSOTW, MetricJSONID: "Attack",
		StartTime: now.Add(time.Hour), EndTime: now.Add(8 * 24 * time.Hour), IsActive: true,
	}
	if err := store.CreateEvent(ctx, futureSOTW); err != nil {
		t.Fatalf("CreateEvent(SOTW): %v", err)
	}
	zezima := vorkathKC(10)
	zezima.Skills = attackXP(500).Skills
	hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{"Zezima": zezima}}
	refresher := &fakeRefresher{}
	svc := NewAccountService(store, NewSnapshotService(store, hiscores), refresher)

	if _, err := svc.AddAccount(ctx, "u1", "g1", "  "); err == nil {
		t.Error("AddAccount(blank RSN) error = nil, want an error")
	}

	res, err := svc.AddAccount(ctx, "u1", "g1", " Zezima ")
	if err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	if res.JoinedGuild {
		t.Error("AddAccount(new RSN).JoinedGuild = true, want false")
	}
	acc, err := store.AccountByRSN(ctx, "Zezima", "u1")
	if err != nil {
		t.Fatalf("AccountByRSN after AddAccount: %v", err)
	}
	// Snapshotted for the running BOTW only; the SOTW has not started.
	if diff := cmp.Diff([]int64{10, 10}, snapshotValues(t, store, botw.ID, acc.ID)); diff != "" {
		t.Errorf("BOTW snapshot after AddAccount mismatch (-want +got):\n%s", diff)
	}
	if got := snapshotValues(t, store, futureSOTW.ID, acc.ID); got != nil {
		t.Errorf("SOTW snapshot before the event starts = %v, want none", got)
	}
	if got := len(hiscores.calls); got != 1 {
		t.Errorf("AddAccount fetched hiscores %d times, want 1", got)
	}

	// Adding the same RSN again keeps the start value and refreshes the current one.
	hiscores.stats["Zezima"] = vorkathKC(12)
	res, err = svc.AddAccount(ctx, "u1", "g1", "zezima")
	if err != nil {
		t.Fatalf("AddAccount(existing): %v", err)
	}
	if !res.JoinedGuild {
		t.Error("AddAccount(existing RSN).JoinedGuild = false, want true")
	}
	if diff := cmp.Diff([]int64{10, 12}, snapshotValues(t, store, botw.ID, acc.ID)); diff != "" {
		t.Errorf("BOTW snapshot after re-adding mismatch (-want +got):\n%s", diff)
	}

	hiscores.stats["Zezima Two"] = vorkathKC(15)
	if err := svc.RenameAccount(ctx, "u1", "g1", "Zezima", "Zezima Two"); err != nil {
		t.Fatalf("RenameAccount: %v", err)
	}
	if diff := cmp.Diff([]int64{10, 15}, snapshotValues(t, store, botw.ID, acc.ID)); diff != "" {
		t.Errorf("BOTW snapshot after rename mismatch (-want +got):\n%s", diff)
	}
	if err := svc.RenameAccount(ctx, "u1", "g1", "Nobody", "Other"); err == nil {
		t.Error("RenameAccount(unknown RSN) error = nil, want an error")
	}

	tracked, err := svc.TrackedAccounts(ctx, "u1")
	if err != nil {
		t.Fatalf("TrackedAccounts: %v", err)
	}
	if len(tracked) != 1 || tracked[0].RSN != "Zezima Two" {
		t.Errorf("TrackedAccounts() = %+v, want only Zezima Two", tracked)
	}

	if err := svc.RemoveAccount(ctx, "u1", "g1", "Nobody"); err == nil {
		t.Error("RemoveAccount(unknown RSN) error = nil, want an error")
	}
	if err := svc.RemoveAccount(ctx, "u1", "g1", "zezima two"); err != nil {
		t.Fatalf("RemoveAccount: %v", err)
	}
	if _, err := store.Account(ctx, acc.ID); !errors.Is(err, database.ErrNotFound) {
		t.Errorf("Account() after RemoveAccount error = %v, want ErrNotFound", err)
	}
	if diff := cmp.Diff([]string{"g1", "g1"}, refresher.guilds); diff != "" {
		t.Errorf("leaderboard refreshes (rename, remove) mismatch (-want +got):\n%s", diff)
	}
}

func TestExitCompetition(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t, "g1", "g2")
	svc := NewAccountService(store, NewSnapshotService(store, &fakeHiscores{}), &fakeRefresher{})
	for _, rsn := range []string{"Main", "Alt"} {
		if _, err := svc.AddAccount(ctx, "u1", "g1", rsn); err != nil {
			t.Fatalf("AddAccount(%q): %v", rsn, err)
		}
	}
	if err := store.EnsureParticipant(ctx, "u1", "g2"); err != nil {
		t.Fatalf("EnsureParticipant(g2): %v", err)
	}

	if err := svc.ExitCompetition(ctx, "u1", "g1"); err != nil {
		t.Fatalf("ExitCompetition: %v", err)
	}

	accounts, err := store.AccountsByDiscordID(ctx, "u1")
	if err != nil {
		t.Fatalf("AccountsByDiscordID: %v", err)
	}
	if len(accounts) != 0 {
		t.Errorf("accounts after ExitCompetition = %d, want 0", len(accounts))
	}
	if _, err := store.Participant(ctx, "u1", "g1"); !errors.Is(err, database.ErrNotFound) {
		t.Errorf("Participant(g1) after ExitCompetition error = %v, want ErrNotFound", err)
	}
	if _, err := store.Participant(ctx, "u1", "g2"); err != nil {
		t.Errorf("Participant(g2) after leaving g1: %v, want it kept", err)
	}
}

func TestGuildService(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t)
	svc := NewGuildService(store)

	got, err := svc.EnsureGuild(ctx, "g1")
	if err != nil {
		t.Fatalf("EnsureGuild(new): %v", err)
	}
	want := &database.Guild{GuildID: "g1", IntervalDay: "Sunday", IntervalTime: "22:00"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("EnsureGuild(new) mismatch (-want +got):\n%s", diff)
	}

	if err := svc.UpdateLogChannel(ctx, "g1", "logs"); err != nil {
		t.Fatalf("UpdateLogChannel: %v", err)
	}
	if err := svc.UpdateDonationChannel(ctx, "g1", "donations"); err != nil {
		t.Fatalf("UpdateDonationChannel: %v", err)
	}
	want.LogChannelID = "logs"
	want.DonationChannelID = "donations"
	got, err = svc.Guild(ctx, "g1")
	if err != nil {
		t.Fatalf("Guild: %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Guild() after updates mismatch (-want +got):\n%s", diff)
	}

	// UpdateLogChannel creates a guild that does not exist yet.
	if err := svc.UpdateLogChannel(ctx, "g2", "logs2"); err != nil {
		t.Fatalf("UpdateLogChannel(new guild): %v", err)
	}
	ids, err := svc.ListGuildIDs(ctx)
	if err != nil {
		t.Fatalf("ListGuildIDs: %v", err)
	}
	if diff := cmp.Diff([]string{"g1", "g2"}, ids, cmpopts.SortSlices(func(a, b string) bool { return a < b })); diff != "" {
		t.Errorf("ListGuildIDs() mismatch (-want +got):\n%s", diff)
	}

	if err := svc.DeleteGuild(ctx, "g2"); err != nil {
		t.Fatalf("DeleteGuild: %v", err)
	}
	if _, err := svc.Guild(ctx, "g2"); !errors.Is(err, database.ErrNotFound) {
		t.Errorf("Guild(g2) after DeleteGuild error = %v, want ErrNotFound", err)
	}
	if n, err := svc.PurgeOrphanedEvents(ctx); err != nil || n != 0 {
		t.Errorf("PurgeOrphanedEvents() = %d, %v, want 0, nil", n, err)
	}
}

// brokenGuildStore fails every Guild lookup and records saves.
type brokenGuildStore struct {
	GuildStore
	saved []*database.Guild
}

func (b *brokenGuildStore) Guild(context.Context, string) (*database.Guild, error) {
	return nil, errors.New("database is locked")
}

func (b *brokenGuildStore) SaveGuild(_ context.Context, g *database.Guild) error {
	b.saved = append(b.saved, g)
	return nil
}

// TestEnsureGuildLookupErrorSavesNothing is a regression test: EnsureGuild
// used to treat any lookup error as "no guild" and save an empty one over
// the guild's channel settings.
func TestEnsureGuildLookupErrorSavesNothing(t *testing.T) {
	store := &brokenGuildStore{}
	svc := NewGuildService(store)

	if _, err := svc.EnsureGuild(t.Context(), "g1"); err == nil {
		t.Error("EnsureGuild() error = nil, want the lookup error")
	}
	if err := svc.UpdateLogChannel(t.Context(), "g1", "logs"); err == nil {
		t.Error("UpdateLogChannel() error = nil, want the lookup error")
	}
	if len(store.saved) != 0 {
		t.Errorf("SaveGuild called %d times, want 0", len(store.saved))
	}
}

func TestParticipantAddPoints(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t, "g1")
	if err := store.EnsureParticipant(ctx, "u1", "g1"); err != nil {
		t.Fatalf("EnsureParticipant: %v", err)
	}
	svc := NewParticipantService(store)

	if err := svc.AddPoints(ctx, "g1", "u1", database.EventTypeBOTW, 5); err != nil {
		t.Fatalf("AddPoints(BOTW): %v", err)
	}
	if err := svc.AddPoints(ctx, "g1", "u1", database.EventTypeSOTW, -2); err != nil {
		t.Fatalf("AddPoints(SOTW): %v", err)
	}
	p, err := store.Participant(ctx, "u1", "g1")
	if err != nil {
		t.Fatalf("Participant: %v", err)
	}
	if p.TotalPointsBOTW != 5 || p.TotalPointsSOTW != -2 {
		t.Errorf("points = (%d, %d), want (5, -2)", p.TotalPointsBOTW, p.TotalPointsSOTW)
	}

	if err := svc.AddPoints(ctx, "g1", "nobody", database.EventTypeBOTW, 1); !errors.Is(err, ErrParticipantNotFound) {
		t.Errorf("AddPoints(unknown user) error = %v, want ErrParticipantNotFound", err)
	}
	if err := svc.AddPoints(ctx, "g1", "u1", "pb", 1); err == nil {
		t.Error("AddPoints(bad event type) error = nil, want an error")
	}
}

func TestStartAndCompleteBOTW(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t, "g1")
	if err := store.EnsureParticipant(ctx, "u1", "g1"); err != nil {
		t.Fatalf("EnsureParticipant: %v", err)
	}
	acc := &database.Account{RSN: "Zezima", DiscordUserID: "u1", IsActive: true}
	if err := store.SaveAccount(ctx, acc); err != nil {
		t.Fatalf("SaveAccount: %v", err)
	}
	hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{"Zezima": vorkathKC(100)}}
	snapshots := NewSnapshotService(store, hiscores)
	svc := NewEventService(store, snapshots, &fakeOSRSConfigProvider{})

	res, err := svc.StartBOTW(ctx, "g1", time.Now().UTC().Add(-time.Minute))
	if err != nil {
		t.Fatalf("StartBOTW: %v", err)
	}
	if res.MetricName != "Vorkath" || res.Event.WeekNumber != 1 || !res.Event.IsActive {
		t.Errorf("StartBOTW() = {MetricName: %q, WeekNumber: %d, IsActive: %t}, want {Vorkath, 1, true}",
			res.MetricName, res.Event.WeekNumber, res.Event.IsActive)
	}
	if res.SnapshotResult == nil || res.SnapshotResult.SuccessCount != 1 {
		t.Errorf("StartBOTW().SnapshotResult = %+v, want 1 snapshot", res.SnapshotResult)
	}
	if diff := cmp.Diff([]int64{100, 100}, snapshotValues(t, store, res.Event.ID, acc.ID)); diff != "" {
		t.Errorf("initial snapshot mismatch (-want +got):\n%s", diff)
	}
	if n, err := snapshots.CountSnapshotsForEvent(ctx, res.Event.ID); err != nil || n != 1 {
		t.Errorf("CountSnapshotsForEvent() = %d, %v, want 1, nil", n, err)
	}
	if err := snapshots.ValidateRolloverCommitReadiness(ctx, []*database.Event{res.Event}, "g1"); err != nil {
		t.Errorf("ValidateRolloverCommitReadiness: %v", err)
	}

	if _, err := svc.StartBOTW(ctx, "g1", time.Now().UTC()); !errors.Is(err, ErrEventAlreadyRunning) {
		t.Errorf("StartBOTW() while running error = %v, want ErrEventAlreadyRunning", err)
	}

	hiscores.stats["Zezima"] = vorkathKC(170)
	if err := svc.CompleteEvent(ctx, res.Event); err != nil {
		t.Fatalf("CompleteEvent: %v", err)
	}
	p, err := store.Participant(ctx, "u1", "g1")
	if err != nil {
		t.Fatalf("Participant: %v", err)
	}
	if p.TotalPointsBOTW != 70 {
		t.Errorf("BOTW points after CompleteEvent = %d, want 70 (70 KC at 1 point each)", p.TotalPointsBOTW)
	}
	if _, err := svc.ActiveEvent(ctx, "g1", database.EventTypeBOTW); !errors.Is(err, database.ErrNoActiveEvent) {
		t.Errorf("ActiveEvent() after CompleteEvent error = %v, want ErrNoActiveEvent", err)
	}

	// A future start creates the event but takes no snapshots yet.
	next, err := svc.StartBOTW(ctx, "g1", time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatalf("StartBOTW(future): %v", err)
	}
	if next.Event.WeekNumber != 2 || next.SnapshotResult != nil {
		t.Errorf("StartBOTW(future) = {WeekNumber: %d, SnapshotResult: %+v}, want {2, nil}", next.Event.WeekNumber, next.SnapshotResult)
	}
	active, err := svc.ActiveEvents(ctx, "g1", database.EventTypeBOTW)
	if err != nil {
		t.Fatalf("ActiveEvents: %v", err)
	}
	if len(active) != 1 || active[0].ID != next.Event.ID {
		t.Errorf("ActiveEvents() = %+v, want only the new event", active)
	}
}

func TestStartSOTWRecordsFailures(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t, "g1")
	for _, u := range []string{"u1", "u2"} {
		if err := store.EnsureParticipant(ctx, u, "g1"); err != nil {
			t.Fatalf("EnsureParticipant: %v", err)
		}
	}
	for _, a := range []*database.Account{
		{RSN: "Found", DiscordUserID: "u1", IsActive: true},
		{RSN: "Renamed", DiscordUserID: "u2", IsActive: true},
	} {
		if err := store.SaveAccount(ctx, a); err != nil {
			t.Fatalf("SaveAccount: %v", err)
		}
	}
	hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{"Found": attackXP(5000)}}
	svc := NewEventService(store, NewSnapshotService(store, hiscores), &fakeOSRSConfigProvider{})

	res, err := svc.StartSOTW(ctx, "g1", time.Now().UTC().Add(-time.Minute))
	if err != nil {
		t.Fatalf("StartSOTW: %v", err)
	}
	if res.MetricName != "Attack" || res.Event.PointsPerXP != 0.001 || res.Event.XPThreshold != 1000 {
		t.Errorf("StartSOTW() = %+v, want the Attack config", res.Event)
	}
	if res.SnapshotResult.SuccessCount != 1 {
		t.Errorf("SnapshotResult.SuccessCount = %d, want 1", res.SnapshotResult.SuccessCount)
	}
	if diff := cmp.Diff([]string{"Renamed"}, res.SnapshotResult.FailedRSNs); diff != "" {
		t.Errorf("SnapshotResult.FailedRSNs mismatch (-want +got):\n%s", diff)
	}
}

func TestUpdateSnapshotsForEvent(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t, "g1")
	event := activeVorkathEvent(t, store, "g1", time.Now().UTC().Add(-time.Hour))
	ok := &database.Account{RSN: "Ok", DiscordUserID: "u1", IsActive: true}
	gone := &database.Account{RSN: "Gone", DiscordUserID: "u2", IsActive: true}
	for _, a := range []*database.Account{ok, gone} {
		if err := store.SaveAccount(ctx, a); err != nil {
			t.Fatalf("SaveAccount: %v", err)
		}
		if err := store.CreateSnapshot(ctx, &database.Snapshot{EventID: event.ID, AccountID: a.ID, StartValue: 1, CurrentValue: 1}); err != nil {
			t.Fatalf("CreateSnapshot: %v", err)
		}
	}
	svc := NewSnapshotService(store, &fakeHiscores{stats: map[string]*osrs.PlayerStats{"Ok": vorkathKC(9)}})

	failed, err := svc.UpdateSnapshotsForEvent(ctx, event)
	if err != nil {
		t.Fatalf("UpdateSnapshotsForEvent: %v", err)
	}
	if diff := cmp.Diff([]string{"Gone: not on hiscores"}, failedRSNs(failed)); diff != "" {
		t.Errorf("failed RSNs mismatch (-want +got):\n%s", diff)
	}
	if failed[0].GuildID != "g1" || failed[0].DiscordUserID != "u2" {
		t.Errorf("failed[0] = %+v, want guild g1 and user u2", failed[0])
	}
	if diff := cmp.Diff([]int64{1, 9}, snapshotValues(t, store, event.ID, ok.ID)); diff != "" {
		t.Errorf("Ok snapshot mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]int64{1, 1}, snapshotValues(t, store, event.ID, gone.ID)); diff != "" {
		t.Errorf("Gone snapshot mismatch (-want +got):\n%s", diff)
	}
}

// TestCreateSnapshotsForAccountLoadError checks that a failed snapshot
// lookup is returned rather than treated as "no snapshot", which would
// create a second snapshot for the account.
func TestCreateSnapshotsForAccountLoadError(t *testing.T) {
	store := newMemSnapshotStore() // its Snapshot method always fails
	svc := NewSnapshotService(store, &fakeHiscores{stats: map[string]*osrs.PlayerStats{"Zezima": vorkathKC(5)}})
	event := &database.Event{ID: 1, Type: database.EventTypeBOTW, BossesToTrack: `["Vorkath"]`}

	err := svc.CreateSnapshotsForAccount(t.Context(), []*database.Event{event}, &database.Account{ID: 7, RSN: "Zezima"})
	if err == nil {
		t.Error("CreateSnapshotsForAccount() error = nil, want the load error")
	}
	if got := store.values(1); len(got) != 0 {
		t.Errorf("snapshots created = %v, want none", got)
	}
}

// TestFailedStartLeavesNoActiveEvent is a regression test: when the initial
// snapshots failed (here: nobody has joined yet), StartBOTW returned an error
// but left the new event active, so the next /start said "already running".
func TestFailedStartLeavesNoActiveEvent(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t, "g1")
	svc := NewEventService(store, NewSnapshotService(store, &fakeHiscores{}), &fakeOSRSConfigProvider{})

	for _, start := range []func(context.Context, string, time.Time) (*StartEventResult, error){svc.StartBOTW, svc.StartSOTW} {
		if _, err := start(ctx, "g1", time.Now().UTC()); err == nil {
			t.Fatal("start with no participants error = nil, want an error")
		}
	}
	for _, typ := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
		if _, err := svc.ActiveEvent(ctx, "g1", typ); !errors.Is(err, database.ErrNoActiveEvent) {
			t.Errorf("ActiveEvent(%s) after failed start error = %v, want ErrNoActiveEvent", typ, err)
		}
	}

	// Retrying fails for the same reason, not because an event is running.
	if _, err := svc.StartBOTW(ctx, "g1", time.Now().UTC()); errors.Is(err, ErrEventAlreadyRunning) {
		t.Errorf("retried StartBOTW() error = %v, want the original error", err)
	}
}

func TestDeactivateLongMissingAccounts(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t, "g1")
	now := time.Now().UTC()
	day := 24 * time.Hour
	accounts := make(map[string]*database.Account)
	missing := func(rsn, recordRSN string, firstAgo, lastAgo time.Duration) {
		t.Helper()
		user := "user-" + rsn
		if err := store.EnsureParticipant(ctx, user, "g1"); err != nil {
			t.Fatalf("EnsureParticipant: %v", err)
		}
		acc := &database.Account{RSN: rsn, DiscordUserID: user, IsActive: true}
		if err := store.SaveAccount(ctx, acc); err != nil {
			t.Fatalf("SaveAccount: %v", err)
		}
		accounts[rsn] = acc
		if recordRSN == "" {
			return
		}
		if err := store.UpsertMissingAccountNotificationFailure(ctx, &database.MissingAccountNotification{
			AccountID: acc.ID, DiscordUserID: user, GuildID: "g1", RSN: recordRSN,
			FirstFailedAt: now.Add(-firstAgo), LastFailedAt: now.Add(-lastAgo),
		}); err != nil {
			t.Fatalf("UpsertMissingAccountNotificationFailure: %v", err)
		}
	}
	missing("Gone", "Gone", 30*day, time.Hour)           // deactivated
	missing("Recent", "Recent", 10*day, time.Hour)       // missing, but not for 4 weeks
	missing("Unconfirmed", "Unconfirmed", 30*day, 5*day) // no recent "not found"
	missing("NewName", "OldName", 30*day, time.Hour)     // record is about the old RSN
	missing("Fine", "", 0, 0)                            // never missing

	svc := NewSnapshotService(store, &fakeHiscores{})
	got, err := svc.DeactivateLongMissingAccounts(ctx, []string{"g1"}, now)
	if err != nil {
		t.Fatalf("DeactivateLongMissingAccounts: %v", err)
	}
	want := []DeactivatedAccount{{AccountID: accounts["Gone"].ID, RSN: "Gone", GuildID: "g1", Since: now.Add(-30 * day)}}
	if diff := cmp.Diff(want, got, cmpopts.EquateApproxTime(time.Millisecond)); diff != "" {
		t.Errorf("DeactivateLongMissingAccounts() mismatch (-want +got):\n%s", diff)
	}

	active, err := store.AccountsByGuild(ctx, "g1")
	if err != nil {
		t.Fatalf("AccountsByGuild: %v", err)
	}
	var rsns []string
	for _, a := range active {
		rsns = append(rsns, a.RSN)
	}
	if diff := cmp.Diff([]string{"Fine", "NewName", "Recent", "Unconfirmed"}, rsns, cmpopts.SortSlices(func(a, b string) bool { return a < b })); diff != "" {
		t.Errorf("active accounts after deactivation mismatch (-want +got):\n%s", diff)
	}
	unresolved, err := store.UnresolvedMissingAccountNotificationsByGuild(ctx, "g1")
	if err != nil {
		t.Fatalf("UnresolvedMissingAccountNotificationsByGuild: %v", err)
	}
	for _, n := range unresolved {
		if n.RSN == "Gone" {
			t.Error("Gone's missing-account record is still unresolved, want it resolved")
		}
	}

	// A second run finds nothing new.
	if got, err := svc.DeactivateLongMissingAccounts(ctx, []string{"g1"}, now); err != nil || len(got) != 0 {
		t.Errorf("second DeactivateLongMissingAccounts() = %+v, %v, want nothing", got, err)
	}
}

func TestAddOrRenameReactivatesAccount(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t, "g1")
	svc := NewAccountService(store, NewSnapshotService(store, &fakeHiscores{}), &fakeRefresher{})
	deactivated := func(rsn string) *database.Account {
		t.Helper()
		if _, err := svc.AddAccount(ctx, "u1", "g1", rsn); err != nil {
			t.Fatalf("AddAccount(%q): %v", rsn, err)
		}
		acc, err := store.AccountByRSN(ctx, rsn, "u1")
		if err != nil {
			t.Fatalf("AccountByRSN: %v", err)
		}
		acc.IsActive = false
		if err := store.SaveAccount(ctx, acc); err != nil {
			t.Fatalf("SaveAccount: %v", err)
		}
		return acc
	}
	isActive := func(id int64) bool {
		t.Helper()
		acc, err := store.Account(ctx, id)
		if err != nil {
			t.Fatalf("Account: %v", err)
		}
		return acc.IsActive
	}

	readded := deactivated("Readded")
	if _, err := svc.AddAccount(ctx, "u1", "g1", "Readded"); err != nil {
		t.Fatalf("AddAccount(again): %v", err)
	}
	if !isActive(readded.ID) {
		t.Error("account re-added with /add is still inactive")
	}

	renamed := deactivated("OldName")
	if err := svc.RenameAccount(ctx, "u1", "g1", "OldName", "NewName"); err != nil {
		t.Fatalf("RenameAccount: %v", err)
	}
	if !isActive(renamed.ID) {
		t.Error("account renamed with /rename is still inactive")
	}
}
