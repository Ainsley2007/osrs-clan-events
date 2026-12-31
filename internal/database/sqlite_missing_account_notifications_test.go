package database

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

func TestMissingAccountNotificationLifecycle(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t, "g1")
	acc := mustSaveAccount(t, store, "OldName", "u1")
	mustSaveParticipant(t, store, "u1", "g1")
	first := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	later := first.Add(3 * time.Hour)

	failure := func(rsn string, at time.Time) {
		t.Helper()
		err := store.UpsertMissingAccountNotificationFailure(ctx, &MissingAccountNotification{
			AccountID: acc.ID, DiscordUserID: "u1", GuildID: "g1", RSN: rsn,
			FirstFailedAt: at, LastFailedAt: at,
		})
		if err != nil {
			t.Fatalf("UpsertMissingAccountNotificationFailure(%q, %v): %v", rsn, at, err)
		}
	}
	unresolved := func() []*MissingAccountNotification {
		t.Helper()
		got, err := store.UnresolvedMissingAccountNotificationsByGuild(ctx, "g1")
		if err != nil {
			t.Fatalf("UnresolvedMissingAccountNotificationsByGuild: %v", err)
		}
		return got
	}
	ignoreID := cmpopts.IgnoreFields(MissingAccountNotification{}, "ID")

	failure("OldName", first)
	failure("NewName", later) // not its name, so nothing happens
	acc.RSN = "NewName"
	if err := store.SaveAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	failure("OldName", first.Add(4*time.Hour))
	failure("NewName", later) // updates the open row; first_failed_at is kept

	want := []*MissingAccountNotification{{
		AccountID: acc.ID, DiscordUserID: "u1", GuildID: "g1", RSN: "NewName",
		FirstFailedAt: first, LastFailedAt: later,
	}}
	pending, err := store.PendingMissingAccountNotifications(ctx)
	if err != nil {
		t.Fatalf("PendingMissingAccountNotifications: %v", err)
	}
	if diff := cmp.Diff(want, pending, ignoreID); diff != "" {
		t.Errorf("PendingMissingAccountNotifications() mismatch (-want +got):\n%s", diff)
	}

	sentAt := later.Add(time.Minute)
	if err := store.MarkMissingAccountNotificationDMSent(ctx, pending[0].ID, sentAt); err != nil {
		t.Fatalf("MarkMissingAccountNotificationDMSent: %v", err)
	}
	pending, err = store.PendingMissingAccountNotifications(ctx)
	if err != nil {
		t.Fatalf("PendingMissingAccountNotifications after DM: %v", err)
	}
	if len(pending) != 0 {
		t.Errorf("PendingMissingAccountNotifications() after DM = %d rows, want 0", len(pending))
	}
	want[0].DMSentAt = &sentAt
	if diff := cmp.Diff(want, unresolved(), ignoreID); diff != "" {
		t.Errorf("UnresolvedMissingAccountNotificationsByGuild() after DM mismatch (-want +got):\n%s", diff)
	}

	if err := store.ResolveMissingAccountNotification(ctx, acc.ID, "g1", later.Add(time.Hour)); err != nil {
		t.Fatalf("ResolveMissingAccountNotification: %v", err)
	}
	if got := unresolved(); len(got) != 0 {
		t.Errorf("UnresolvedMissingAccountNotificationsByGuild() after resolve = %d rows, want 0", len(got))
	}

	// A new failure after resolving opens a fresh notification.
	again := later.Add(24 * time.Hour)
	failure("NewName", again)
	want = []*MissingAccountNotification{{
		AccountID: acc.ID, DiscordUserID: "u1", GuildID: "g1", RSN: "NewName",
		FirstFailedAt: again, LastFailedAt: again,
	}}
	if diff := cmp.Diff(want, unresolved(), ignoreID); diff != "" {
		t.Errorf("UnresolvedMissingAccountNotificationsByGuild() after new failure mismatch (-want +got):\n%s", diff)
	}
}

func TestUnresolvedMissingAccountNotificationsOrder(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t, "g1", "g2")
	mustSaveParticipant(t, store, "u1", "g1")
	mustSaveParticipant(t, store, "u1", "g2")
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	// Insertion order differs from both sort orders.
	rows := []struct {
		rsn, guild              string
		firstFailed, lastFailed time.Duration
	}{
		{"Middle", "g1", 2 * time.Minute, time.Hour},
		{"Oldest", "g1", 3 * time.Minute, 0},
		{"Newest", "g1", 1 * time.Minute, 2 * time.Hour},
		{"OtherGuild", "g2", 0, 3 * time.Hour},
	}
	for _, r := range rows {
		acc := mustSaveAccount(t, store, r.rsn, "u1")
		err := store.UpsertMissingAccountNotificationFailure(ctx, &MissingAccountNotification{
			AccountID: acc.ID, DiscordUserID: "u1", GuildID: r.guild, RSN: r.rsn,
			FirstFailedAt: base.Add(r.firstFailed), LastFailedAt: base.Add(r.lastFailed),
		})
		if err != nil {
			t.Fatalf("UpsertMissingAccountNotificationFailure(%q): %v", r.rsn, err)
		}
	}

	got, err := store.UnresolvedMissingAccountNotificationsByGuild(ctx, "g1")
	if err != nil {
		t.Fatalf("UnresolvedMissingAccountNotificationsByGuild: %v", err)
	}
	var rsns []string
	for _, n := range got {
		rsns = append(rsns, n.RSN)
	}
	if diff := cmp.Diff([]string{"Newest", "Middle", "Oldest"}, rsns); diff != "" {
		t.Errorf("UnresolvedMissingAccountNotificationsByGuild() RSNs (newest failure first) mismatch (-want +got):\n%s", diff)
	}

	pending, err := store.PendingMissingAccountNotifications(ctx)
	if err != nil {
		t.Fatalf("PendingMissingAccountNotifications: %v", err)
	}
	rsns = nil
	for _, n := range pending {
		rsns = append(rsns, n.RSN)
	}
	if diff := cmp.Diff([]string{"OtherGuild", "Newest", "Middle", "Oldest"}, rsns); diff != "" {
		t.Errorf("PendingMissingAccountNotifications() RSNs (first failure first) mismatch (-want +got):\n%s", diff)
	}
}

func TestMissingAccountWeeklySummary(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t, "g1")
	should := func(week string) bool {
		t.Helper()
		got, err := store.ShouldSendMissingAccountWeeklySummary(ctx, "g1", week)
		if err != nil {
			t.Fatalf("ShouldSendMissingAccountWeeklySummary(%q): %v", week, err)
		}
		return got
	}
	mark := func(week string) {
		t.Helper()
		if err := store.MarkMissingAccountWeeklySummarySent(ctx, "g1", week, time.Now().UTC()); err != nil {
			t.Fatalf("MarkMissingAccountWeeklySummarySent(%q): %v", week, err)
		}
	}

	if !should("2026-W50") {
		t.Error("ShouldSend() before any summary = false, want true")
	}
	mark("2026-W50")
	if should("2026-W50") {
		t.Error("ShouldSend() for the week already sent = true, want false")
	}
	if !should("2026-W51") {
		t.Error("ShouldSend() for the next week = false, want true")
	}
	mark("2026-W51") // second mark updates the guild's row
	if should("2026-W51") {
		t.Error("ShouldSend() after marking the next week = true, want false")
	}
}
