package competition

import (
	"context"
	"errors"
	"strings"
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
	want.LogChannelID = "logs"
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

func TestStartAndStopWeek(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t, "g1")
	if err := store.EnsureParticipant(ctx, "u1", "g1"); err != nil {
		t.Fatalf("EnsureParticipant: %v", err)
	}
	acc := &database.Account{RSN: "Zezima", DiscordUserID: "u1", IsActive: true}
	if err := store.SaveAccount(ctx, acc); err != nil {
		t.Fatalf("SaveAccount: %v", err)
	}
	stats := func(kc int, xp int64) *osrs.PlayerStats {
		s := vorkathKC(kc)
		s.Skills = attackXP(xp).Skills
		return s
	}
	hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{"Zezima": stats(100, 5000)}}
	snapshots := NewSnapshotService(store, hiscores)
	svc := NewEventService(store, snapshots, NewPointsService(store, alwaysPays), &fakeOSRSConfigProvider{})

	botw, sotw, err := svc.StartWeek(ctx, "g1")
	if err != nil {
		t.Fatalf("StartWeek: %v", err)
	}
	if botw.MetricJSONID != "Vorkath" || botw.WeekNumber != 1 || !botw.IsActive || botw.ThresholdKC != 50 {
		t.Errorf("Boss = %+v, want the Vorkath config in week 1", botw)
	}
	if sotw.MetricJSONID != "Attack" || sotw.WeekNumber != 1 || !sotw.IsActive || sotw.PointsPerXP != 0.001 || sotw.XPThreshold != 1000 {
		t.Errorf("Skill = %+v, want the Attack config in week 1", sotw)
	}
	if diff := cmp.Diff([]int64{100, 100}, snapshotValues(t, store, botw.ID, acc.ID)); diff != "" {
		t.Errorf("Boss snapshot mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]int64{5000, 5000}, snapshotValues(t, store, sotw.ID, acc.ID)); diff != "" {
		t.Errorf("Skill snapshot mismatch (-want +got):\n%s", diff)
	}
	if err := snapshots.ValidateRolloverCommitReadiness(ctx, []*database.Event{botw}, "g1"); err != nil {
		t.Errorf("ValidateRolloverCommitReadiness: %v", err)
	}
	if _, _, err := svc.StartWeek(ctx, "g1"); !errors.Is(err, ErrEventAlreadyRunning) {
		t.Errorf("StartWeek() while running error = %v, want ErrEventAlreadyRunning", err)
	}

	hiscores.stats["Zezima"] = stats(170, 5100)
	stopped, err := svc.StopWeek(ctx, "g1")
	if err != nil {
		t.Fatalf("StopWeek: %v", err)
	}
	var got []string
	for _, e := range stopped {
		got = append(got, string(e.Event.Type)+": "+e.String())
	}
	if diff := cmp.Diff([]string{"botw: 1 member got points", "sotw: no points, because nobody reached the minimum"}, got); diff != "" {
		t.Errorf("StopWeek() mismatch (-want +got):\n%s", diff)
	}
	if total, err := store.TotalPoints(ctx, "g1", "u1"); err != nil || total != 8000 {
		t.Errorf("TotalPoints() after StopWeek = %d, %v, want 8000 (minimum and first place)", total, err)
	}
	if _, err := svc.StopWeek(ctx, "g1"); !errors.Is(err, ErrNothingToStop) {
		t.Errorf("second StopWeek() error = %v, want ErrNothingToStop", err)
	}
	if botw, _, err := svc.StartWeek(ctx, "g1"); err != nil || botw.WeekNumber != 2 {
		t.Errorf("StartWeek() after StopWeek = %+v, %v, want week 2", botw, err)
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

// A week that cannot start for one of the two starts neither.
func TestFailedStartLeavesNoActiveEvent(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t, "g1")
	hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{"Zezima": vorkathKC(100)}} // without skills
	svc := NewEventService(store, NewSnapshotService(store, hiscores), nil, &fakeOSRSConfigProvider{})
	wantNoStart := func(want string) {
		t.Helper()
		if _, _, err := svc.StartWeek(ctx, "g1"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("StartWeek() error = %v, want it to contain %q", err, want)
		}
		for _, typ := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
			if events, err := store.AllEventsByGuildAndType(ctx, "g1", typ); err != nil || len(events) != 0 {
				t.Errorf("%d %s events after a failed start, %v, want none", len(events), typ, err)
			}
		}
	}
	wantNoStart("no participants found")
	if err := store.EnsureParticipant(ctx, "u1", "g1"); err != nil {
		t.Fatalf("EnsureParticipant: %v", err)
	}
	if err := store.SaveAccount(ctx, &database.Account{RSN: "Zezima", DiscordUserID: "u1", IsActive: true}); err != nil {
		t.Fatalf("SaveAccount: %v", err)
	}
	wantNoStart("skill Attack not found")
}

func TestFetchProblemWhenTheDatabaseFails(t *testing.T) {
	store := newMemSnapshotStore()
	store.snapshotsErr = errors.New("database is locked")
	events := []*database.Event{{ID: 1, GuildID: "g1", Type: database.EventTypeBOTW}}
	result, err := NewSnapshotService(store, &fakeHiscores{}).UpdateSnapshotsForEventsWithResult(t.Context(), events)
	if err != nil {
		t.Fatalf("UpdateSnapshotsForEventsWithResult: %v", err)
	}
	if err := fetchProblem(t.Context(), "g1", result, nil); err == nil || !strings.Contains(err.Error(), "database is locked") {
		t.Errorf("fetchProblem() = %v, want the database error, so nothing is paid on old values", err)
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
