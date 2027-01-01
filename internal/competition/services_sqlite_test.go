package competition

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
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
	got, err = store.Guild(ctx, "g1")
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
	if _, err := store.Guild(ctx, "g2"); !errors.Is(err, database.ErrNotFound) {
		t.Errorf("Guild(g2) after DeleteGuild error = %v, want ErrNotFound", err)
	}
	if n, err := svc.PurgeOrphanedEvents(ctx); err != nil || n != 0 {
		t.Errorf("PurgeOrphanedEvents() = %d, %v, want 0, nil", n, err)
	}
}

// brokenGuildStore fails every Guild lookup and counts writes.
type brokenGuildStore struct {
	GuildStore
	writes int
}

func (b *brokenGuildStore) Guild(context.Context, string) (*database.Guild, error) {
	return nil, errors.New("database is locked")
}

func (b *brokenGuildStore) CreateGuild(context.Context, string) error { b.writes++; return nil }

func (b *brokenGuildStore) SetLogChannel(context.Context, string, string) error {
	b.writes++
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
	if store.writes != 0 {
		t.Errorf("wrote %d times, want 0", store.writes)
	}
}

func TestStartWeek(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t, "g1")
	if err := store.EnsureParticipant(ctx, "u1", "g1"); err != nil {
		t.Fatalf("EnsureParticipant: %v", err)
	}
	acc := &database.Account{RSN: "Zezima", DiscordUserID: "u1", IsActive: true}
	if err := store.SaveAccount(ctx, acc); err != nil {
		t.Fatalf("SaveAccount: %v", err)
	}
	stats := vorkathKC(100)
	stats.Skills = attackXP(5000).Skills
	hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{"Zezima": stats}}
	snapshots := NewSnapshotService(store, hiscores)
	svc := NewEventService(store, snapshots, &fakeOSRSConfigProvider{})

	started, err := svc.StartWeek(ctx, "g1", new(sync.Mutex))
	if err != nil || len(started.Events) != 2 {
		t.Fatalf("StartWeek() = %+v, %v, want a Boss and a Skill", started, err)
	}
	botw, sotw := started.Events[0], started.Events[1]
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
	var running *WeekRunningError
	if _, err := svc.StartWeek(ctx, "g1", new(sync.Mutex)); !errors.As(err, &running) || len(running.Events) != 2 {
		t.Errorf("StartWeek() while running error = %v, want a WeekRunningError with both weeks", err)
	}

	for _, event := range []*database.Event{botw, sotw} {
		if err := store.DeactivateEvent(ctx, event.ID); err != nil {
			t.Fatalf("DeactivateEvent: %v", err)
		}
	}
	if started, err := svc.StartWeek(ctx, "g1", new(sync.Mutex)); err != nil || started.Events[0].WeekNumber != 2 {
		t.Errorf("StartWeek() after the week = %+v, %v, want week 2", started, err)
	}
}

// hiscoresDuring runs something during the first lookup.
type hiscoresDuring struct {
	Hiscores
	run sync.Once
	do  func()
}

func (h *hiscoresDuring) PlayerStats(ctx context.Context, rsn string) (*osrs.PlayerStats, error) {
	h.run.Do(h.do)
	return h.Hiscores.PlayerStats(ctx, rsn)
}

// What starts while the accounts are looked up does not start again.
func TestAnotherStartDuringTheLookup(t *testing.T) {
	for _, tt := range []struct {
		name      string
		meanwhile []database.EventType
		want      []database.EventType // that StartWeek starts
	}{
		{"the Boss", []database.EventType{database.EventTypeBOTW}, []database.EventType{database.EventTypeSOTW}},
		{"the Skill", []database.EventType{database.EventTypeSOTW}, []database.EventType{database.EventTypeBOTW}},
		{"both", []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			store := newSQLiteStore(t, "g1")
			if err := store.EnsureParticipant(ctx, "u1", "g1"); err != nil {
				t.Fatalf("EnsureParticipant: %v", err)
			}
			if err := store.SaveAccount(ctx, &database.Account{RSN: "Zezima", DiscordUserID: "u1", IsActive: true}); err != nil {
				t.Fatalf("SaveAccount: %v", err)
			}
			stats := vorkathKC(100)
			stats.Skills = attackXP(5000).Skills
			first := make(map[database.EventType]int64) // event ID
			hiscores := &hiscoresDuring{Hiscores: &fakeHiscores{stats: map[string]*osrs.PlayerStats{"Zezima": stats}}, do: func() {
				for _, eventType := range tt.meanwhile {
					now := time.Now().UTC()
					event := &database.Event{GuildID: "g1", Type: eventType, WeekNumber: 1, MetricJSONID: "Other", BossesToTrack: "[]", StartTime: now, EndTime: now.AddDate(0, 0, 7), IsActive: true}
					if err := store.CreateEvent(ctx, event); err != nil {
						t.Errorf("CreateEvent: %v", err)
					}
					first[eventType] = event.ID
				}
			}}
			started, err := NewEventService(store, NewSnapshotService(store, hiscores), &fakeOSRSConfigProvider{}).StartWeek(ctx, "g1", new(sync.Mutex))
			var running *WeekRunningError
			if tt.want == nil && !errors.As(err, &running) || tt.want != nil && err != nil {
				t.Fatalf("StartWeek() error = %v, want it to start %v", err, tt.want)
			}
			var got []database.EventType
			if started != nil {
				for _, event := range started.Events {
					got = append(got, event.Type)
				}
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("started (-want +got):\n%s", diff)
			}
			for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
				events, err := store.AllEventsByGuildAndType(ctx, "g1", eventType)
				if err != nil || len(events) != 1 || first[eventType] != 0 && events[0].ID != first[eventType] {
					t.Errorf("%s events = %+v, %v, want one, and the first to start", eventType, events, err)
				}
			}
		})
	}
}

// A new week must not start with the value of an account that was replaced while
// the accounts were looked up.
func TestRenameDuringTheLookupOfANewWeek(t *testing.T) {
	player := func(kc int, xp int64) *osrs.PlayerStats {
		return &osrs.PlayerStats{Activities: vorkathKC(kc).Activities, Skills: attackXP(xp).Skills}
	}
	for _, rename := range []struct {
		to          string
		first, want []int64 // start values of the boss and the skill: at the start, and after the next update
	}{
		{"New", nil, []int64{1500, 9000}},
		{"old-NAME", []int64{3, 100}, []int64{3, 100}},
	} {
		for _, kind := range []string{"week change", "first week"} {
			t.Run(kind+" "+rename.to, func(t *testing.T) {
				ctx := t.Context()
				store := newSQLiteStore(t, "g1")
				if err := store.EnsureParticipant(ctx, "u1", "g1"); err != nil {
					t.Fatal(err)
				}
				hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{
					"Old Name": player(3, 100), "old-NAME": player(4, 200), "New": player(1500, 9000)}}
				accounts := newAccounts(store, hiscores)
				acc := mustAdd(t, accounts, "u1", "Old Name")
				during := &hiscoresDuring{Hiscores: hiscores, do: func() {
					if _, err := accounts.RenameAccount(ctx, "g1", "u1", acc.ID, "Old Name", rename.to); err != nil {
						t.Errorf("RenameAccount: %v", err)
					}
				}}
				snapshots := NewSnapshotService(store, during)
				events := NewEventService(store, snapshots, &fakeOSRSConfigProvider{})

				if kind == "first week" {
					if _, err := events.StartWeek(ctx, "g1", new(sync.Mutex)); err != nil {
						t.Fatal(err)
					}
				} else {
					end := time.Now().UTC()
					ending := []*database.Event{activeVorkathEvent(t, store, "g1", end.AddDate(0, 0, -7))}
					skill := &database.Event{GuildID: "g1", Type: database.EventTypeSOTW, MetricJSONID: "Attack", StartTime: ending[0].StartTime, EndTime: end, IsActive: true}
					if err := store.CreateEvent(ctx, skill); err != nil {
						t.Fatal(err)
					}
					ending = append(ending, skill)
					result, err := snapshots.UpdateSnapshotsForEventsWithResult(ctx, ending)
					if err != nil {
						t.Fatal(err)
					}
					for _, event := range ending {
						prepared, err := events.PrepareRolloverEvent(ctx, "g1", event.Type, end)
						if err != nil {
							t.Fatal(err)
						}
						if err := store.DeactivateEvent(ctx, event.ID); err != nil {
							t.Fatal(err)
						}
						if err := events.CommitRolloverEvent(ctx, prepared, result.FetchedStats); err != nil {
							t.Fatal(err)
						}
					}
				}

				var running []*database.Event
				starts := func() (values []int64) {
					t.Helper()
					running = nil
					for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
						event, err := store.ActiveEvent(ctx, "g1", eventType)
						if err != nil {
							t.Fatal(err)
						}
						running = append(running, event)
						saved, err := store.SnapshotsByEvent(ctx, event.ID)
						if err != nil {
							t.Fatal(err)
						}
						for _, snapshot := range saved {
							values = append(values, snapshot.StartValue)
						}
					}
					return values
				}
				if diff := cmp.Diff(rename.first, starts()); diff != "" {
					t.Errorf("start values (-want +got):\n%s", diff)
				}
				if _, err := snapshots.UpdateSnapshotsForEventsWithResult(ctx, running); err != nil {
					t.Fatal(err)
				}
				if diff := cmp.Diff(rename.want, starts()); diff != "" {
					t.Errorf("start values after the next update (-want +got):\n%s", diff)
				}
			})
		}
	}
}

// A server without accounts gets a week too, without asking the hiscores.
func TestStartWeekWithoutAccounts(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t, "g1")
	snapshots := NewSnapshotService(store, &fakeHiscores{})
	started, err := NewEventService(store, snapshots, &fakeOSRSConfigProvider{}).StartWeek(ctx, "g1", new(sync.Mutex))
	if err != nil || len(started.Events) != 2 || len(started.NotFound) != 0 {
		t.Fatalf("StartWeek() = %+v, %v, want a Boss and a Skill", started, err)
	}
	if n, err := snapshots.CreateInitialSnapshots(ctx, started.Events[0].ID, "g1", "Vorkath"); n != 0 || err != nil {
		t.Errorf("CreateInitialSnapshots() = %d, %v, want nothing to do", n, err)
	}
}

// A week that cannot start for one of the two starts neither.
func TestFailedStartLeavesNoActiveEvent(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t, "g1")
	hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{"Zezima": vorkathKC(100)}} // without skills
	svc := NewEventService(store, NewSnapshotService(store, hiscores), &fakeOSRSConfigProvider{})
	wantNoStart := func(want string) {
		t.Helper()
		if _, err := svc.StartWeek(ctx, "g1", new(sync.Mutex)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("StartWeek() error = %v, want it to contain %q", err, want)
		}
		for _, typ := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
			if events, err := store.AllEventsByGuildAndType(ctx, "g1", typ); err != nil || len(events) != 0 {
				t.Errorf("%d %s events after a failed start, %v, want none", len(events), typ, err)
			}
		}
	}
	if err := store.EnsureParticipant(ctx, "u1", "g1"); err != nil {
		t.Fatalf("EnsureParticipant: %v", err)
	}
	if err := store.SaveAccount(ctx, &database.Account{RSN: "Zezima", DiscordUserID: "u1", IsActive: true}); err != nil {
		t.Fatalf("SaveAccount: %v", err)
	}
	wantNoStart("skill Attack not found")
}

func TestNotFoundRSNs(t *testing.T) {
	result := &UpdateSnapshotsForEventsResult{
		FailedUpdates:  []FailedAccountUpdate{{RSN: "Renamed", Error: &osrs.PlayerNotFoundError{}}, {RSN: "Down", Error: &osrs.APIError{StatusCode: 503}}},
		ParkedAccounts: []ParkedAccount{{RSN: "Missing for days"}},
	}
	if diff := cmp.Diff([]string{"Missing for days", "Renamed"}, notFoundRSNs(result)); diff != "" {
		t.Errorf("notFoundRSNs() mismatch (-want +got):\n%s", diff)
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

// newAccounts returns an AccountService that thinks that the members in left are
// not in the server any more.
func newAccounts(store *database.SQLiteStore, hiscores Hiscores, left ...string) *AccountService {
	return NewAccountService(store, NewSnapshotService(store, hiscores), func(_ context.Context, _, user string) bool { return slices.Contains(left, user) })
}

func mustAdd(t *testing.T, svc *AccountService, user, name string) *database.Account {
	t.Helper()
	results, _, err := svc.AddAccounts(t.Context(), "g1", user, []string{name})
	if err != nil || len(results) != 1 || results[0].Account == nil {
		t.Fatalf("AddAccounts(%q) = %+v, %v, want one account", name, results, err)
	}
	return results[0].Account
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
	hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{"Zezima": vorkathKC(10), "Zezima Two": vorkathKC(15)}}
	svc := newAccounts(store, hiscores)

	acc := mustAdd(t, svc, "u1", "Zezima")
	if diff := cmp.Diff([]int64{10, 10}, snapshotValues(t, store, botw.ID, acc.ID)); diff != "" {
		t.Errorf("BOTW snapshot after AddAccounts mismatch (-want +got):\n%s", diff)
	}
	if got := snapshotValues(t, store, futureSOTW.ID, acc.ID); got != nil {
		t.Errorf("SOTW snapshot before the event starts = %v, want none", got)
	}
	if got := len(hiscores.calls); got != 1 {
		t.Errorf("AddAccounts fetched hiscores %d times, want 1", got)
	}

	delete(hiscores.stats, "Zezima")
	if result, err := svc.RenameAccount(ctx, "g1", "u1", acc.ID, "Zezima", "Zezima Two"); err != nil || result.Problem != 0 || result.Account.RSN != "Zezima Two" {
		t.Fatalf("RenameAccount = %+v, %v", result, err)
	}
	if diff := cmp.Diff([]int64{10, 15}, snapshotValues(t, store, botw.ID, acc.ID)); diff != "" {
		t.Errorf("BOTW snapshot after rename mismatch (-want +got):\n%s", diff)
	}
	if _, err := svc.RenameAccount(ctx, "g1", "u1", acc.ID, "Zezima", "Other"); !errors.Is(err, ErrAccountGone) {
		t.Errorf("RenameAccount(old name) error = %v, want ErrAccountGone", err)
	}
	if err := svc.RemoveAccount(ctx, "u1", acc.ID, "Zezima"); !errors.Is(err, ErrAccountGone) {
		t.Errorf("RemoveAccount(old name) error = %v, want ErrAccountGone", err)
	}
	if err := svc.RemoveAccount(ctx, "u2", acc.ID, "Zezima Two"); !errors.Is(err, ErrAccountGone) {
		t.Errorf("RemoveAccount(other member) error = %v, want ErrAccountGone", err)
	}
	if err := svc.RemoveAccount(ctx, "u1", acc.ID, "Zezima Two"); err != nil {
		t.Fatalf("RemoveAccount: %v", err)
	}
	if _, err := store.Account(ctx, acc.ID); !errors.Is(err, database.ErrNotFound) {
		t.Errorf("Account() after RemoveAccount error = %v, want ErrNotFound", err)
	}
}

func TestRenameLooksUpTheOldName(t *testing.T) {
	serverError := &osrs.APIError{StatusCode: 503}
	for _, tt := range []struct {
		name         string
		to           string
		errs         map[string]error
		want         NameResult
		boss, attack []int64
	}{
		{"the old name is gone", "New", map[string]error{"Old": &osrs.PlayerNotFoundError{}}, NameResult{Name: "New"}, []int64{3, 1500}, []int64{100, 9000}},
		{"the old name is still there", "New", nil, NameResult{Name: "New", OtherAccount: true}, []int64{1500, 1500}, []int64{9000, 9000}},
		{"no answer about the old name", "New", map[string]error{"Old": serverError}, NameResult{Name: "New", Problem: NameNotChecked}, []int64{3, 10}, []int64{100, 200}},
		{"no answer at all", "New", map[string]error{"Old": serverError, "New": serverError}, NameResult{Name: "New", Problem: NameNotChecked}, []int64{3, 10}, []int64{100, 200}},
		{"no answer about the new name of another account", "New", map[string]error{"New": serverError}, NameResult{Name: "New", OtherAccount: true, Unchecked: true}, nil, nil},
		{"no answer about the new name", "New", map[string]error{"Old": &osrs.PlayerNotFoundError{}, "New": serverError}, NameResult{Name: "New", Unchecked: true}, []int64{3, 10}, []int64{100, 200}},
		{"only capitals", "OLD", map[string]error{"Old": serverError}, NameResult{Name: "OLD"}, []int64{3, 10}, []int64{100, 200}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			store := newSQLiteStore(t, "g1")
			boss := activeVorkathEvent(t, store, "g1", time.Now().UTC().Add(-time.Hour))
			skill := &database.Event{GuildID: "g1", Type: database.EventTypeSOTW, MetricJSONID: "Attack", StartTime: boss.StartTime, EndTime: boss.EndTime, IsActive: true}
			if err := store.CreateEvent(ctx, skill); err != nil {
				t.Fatal(err)
			}
			player := func(kc int, xp int64) *osrs.PlayerStats {
				return &osrs.PlayerStats{Activities: vorkathKC(kc).Activities, Skills: attackXP(xp).Skills}
			}
			hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{"Old": player(3, 100), "OLD": player(10, 200), "New": player(1500, 9000)}}
			svc := newAccounts(store, hiscores)
			acc := mustAdd(t, svc, "u1", "Old")
			for event, value := range map[*database.Event]int64{boss: 10, skill: 200} {
				snapshot, err := store.Snapshot(ctx, event.ID, acc.ID)
				if err != nil {
					t.Fatal(err)
				}
				if err := store.UpdateSnapshotCurrentValue(ctx, snapshot.ID, value); err != nil {
					t.Fatal(err)
				}
			}

			hiscores.errs = tt.errs
			got, err := svc.RenameAccount(ctx, "g1", "u1", acc.ID, "Old", tt.to)
			if err != nil {
				t.Fatal(err)
			}
			got.Account = nil
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("RenameAccount (-want +got):\n%s", diff)
			}
			wantName := tt.to
			if tt.want.Problem != 0 {
				wantName = "Old"
			}
			if saved, err := store.Account(ctx, acc.ID); err != nil || saved.RSN != wantName {
				t.Errorf("account = %+v, %v, want the name %s", saved, err, wantName)
			}
			if diff := cmp.Diff(tt.boss, snapshotValues(t, store, boss.ID, acc.ID)); diff != "" {
				t.Errorf("boss (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.attack, snapshotValues(t, store, skill.ID, acc.ID)); diff != "" {
				t.Errorf("skill (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSplitNames(t *testing.T) {
	got := SplitNames("Ada Main\r\n\n , Ada\u00a0Alt,ada_main\nADA-ALT\n  Bob  ")
	if diff := cmp.Diff([]string{"Ada Main", "Ada Alt", "Bob"}, got); diff != "" {
		t.Errorf("SplitNames (-want +got):\n%s", diff)
	}
}

// A member who left the server but is in another one of the bot keeps the account.
func TestAnAccountOfSomebodyWhoLeft(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t, "g1", "g2")
	hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{"Main": vorkathKC(5)}}
	old := mustAdd(t, newAccounts(store, hiscores), "gone", "Main")
	if err := store.EnsureParticipant(ctx, "gone", "g2"); err != nil {
		t.Fatal(err)
	}
	svc := newAccounts(store, hiscores, "gone")
	first := mustAdd(t, svc, "u1", "Main")
	if _, err := store.Account(ctx, old.ID); err != nil {
		t.Errorf("account that counts in another server: %v", err)
	}
	if err := svc.RemoveAccount(ctx, "u1", first.ID, "Main"); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteParticipant(ctx, "gone", "g2"); err != nil {
		t.Fatal(err)
	}
	mustAdd(t, svc, "u1", "Main")
	if _, err := store.Account(ctx, old.ID); !errors.Is(err, database.ErrNotFound) {
		t.Errorf("account of somebody who left = %v, want it gone", err)
	}
}

// A renamed account starts clean: the case of the old name is closed, and a
// failure of the old name that comes in late does not open one.
func TestRenameClosesTheMissingAccount(t *testing.T) {
	ctx := t.Context()
	store := newSQLiteStore(t, "g1")
	hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{"Old Name": vorkathKC(5), "New Name": vorkathKC(5)}}
	svc := newAccounts(store, hiscores)
	acc := mustAdd(t, svc, "u1", "Old Name")
	if err := store.EnsureParticipant(ctx, "u1", "g1"); err != nil {
		t.Fatal(err)
	}
	fail := func(rsn string) {
		t.Helper()
		now := time.Now().UTC()
		if err := store.UpsertMissingAccountNotificationFailure(ctx, &database.MissingAccountNotification{
			AccountID: acc.ID, DiscordUserID: "u1", GuildID: "g1", RSN: rsn, FirstFailedAt: now, LastFailedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	pending := func() string {
		t.Helper()
		notifications, err := store.PendingMissingAccountNotifications(ctx)
		if err != nil {
			t.Fatal(err)
		}
		names := ""
		for _, n := range notifications {
			names += n.RSN + " "
			if err := store.MarkMissingAccountNotificationDMSent(ctx, n.ID, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		return names
	}
	fail("Old Name")
	if got := pending(); got != "Old Name " {
		t.Fatalf("messages to send = %q", got)
	}
	acc.IsActive = false
	if err := store.SaveAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	if statuses, err := svc.Accounts(ctx, "g1", "u1"); err != nil || !statuses[0].Missing {
		t.Errorf("Accounts = %+v, %v, want it missing", statuses, err)
	}
	delete(hiscores.stats, "Old Name")
	if _, err := svc.RenameAccount(ctx, "g1", "u1", acc.ID, "Old Name", "New Name"); err != nil {
		t.Fatal(err)
	}
	if statuses, err := svc.Accounts(ctx, "g1", "u1"); err != nil || statuses[0].Missing || !statuses[0].IsActive {
		t.Errorf("Accounts after the rename = %+v, %v, want it back", statuses, err)
	}
	fail("Old Name")
	if got := pending(); got != "" {
		t.Errorf("messages about the old name = %q, want none", got)
	}
	fail("New Name")
	if got := pending(); got != "New Name " {
		t.Errorf("messages after a new miss = %q, want one", got)
	}
}
