package database

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestSnapshotLifecycle(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t, "g1")
	now := time.Now().UTC()
	event := mustCreateEvent(t, store, &Event{
		GuildID: "g1", Type: EventTypeBOTW, MetricJSONID: "vorkath",
		StartTime: now, EndTime: now.Add(time.Hour), IsActive: true,
	})
	mustSaveParticipant(t, store, "u1", "g1")
	mustSaveParticipant(t, store, "u2", "g1")
	acc1 := mustSaveAccount(t, store, "One", "u1")
	acc2 := mustSaveAccount(t, store, "Two", "u2")

	if _, err := store.Snapshot(ctx, event.ID, acc1.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Snapshot() before create error = %v, want ErrNotFound", err)
	}

	snap1 := &Snapshot{EventID: event.ID, AccountID: acc1.ID, StartValue: 100, CurrentValue: 100}
	snap2 := &Snapshot{EventID: event.ID, AccountID: acc2.ID, StartValue: 50, CurrentValue: 50}
	for _, s := range []*Snapshot{snap1, snap2} {
		if err := store.CreateSnapshot(ctx, s); err != nil {
			t.Fatalf("CreateSnapshot(%+v): %v", s, err)
		}
	}

	if err := store.UpdateSnapshotCurrentValue(ctx, snap1.ID, 112); err != nil {
		t.Fatalf("UpdateSnapshotCurrentValue: %v", err)
	}
	snap1.CurrentValue = 112

	got, err := store.Snapshot(ctx, event.ID, acc1.ID)
	if err != nil {
		t.Fatalf("Snapshot(): %v", err)
	}
	if diff := cmp.Diff(snap1, got); diff != "" {
		t.Errorf("Snapshot() mismatch (-want +got):\n%s", diff)
	}

	byEvent, err := store.SnapshotsByEvent(ctx, event.ID)
	if err != nil {
		t.Fatalf("SnapshotsByEvent: %v", err)
	}
	if diff := cmp.Diff([]*Snapshot{snap1, snap2}, byEvent); diff != "" {
		t.Errorf("SnapshotsByEvent() mismatch (-want +got):\n%s", diff)
	}

	withAccounts, err := store.SnapshotsWithAccounts(ctx, event.ID)
	if err != nil {
		t.Fatalf("SnapshotsWithAccounts: %v", err)
	}
	want := []*SnapshotWithAccount{
		{Snapshot: snap1, Account: acc1},
		{Snapshot: snap2, Account: acc2},
	}
	if diff := cmp.Diff(want, withAccounts); diff != "" {
		t.Errorf("SnapshotsWithAccounts() mismatch (-want +got):\n%s", diff)
	}
}
