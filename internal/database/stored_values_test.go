package database

import (
	"context"
	"testing"
	"time"
)

// TestStoredValuesUnchanged checks that the typed EventType and
// PBSubmissionStatus constants are written to and read from the database as
// the same plain strings the production data already holds.
func TestStoredValuesUnchanged(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	if err := store.SaveGuild(ctx, &Guild{GuildID: "g1"}); err != nil {
		t.Fatalf("save guild: %v", err)
	}

	now := time.Now().UTC()
	for _, typ := range []EventType{EventTypeBOTW, EventTypeSOTW} {
		e := &Event{GuildID: "g1", Type: typ, WeekNumber: 1, MetricJSONID: "m", StartTime: now, EndTime: now.Add(time.Hour), IsActive: false}
		if err := store.CreateEvent(ctx, e); err != nil {
			t.Fatalf("create %s event: %v", typ, err)
		}
		var raw string
		if err := store.db.QueryRowContext(ctx, `SELECT type FROM events WHERE id = ?`, e.ID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		if raw != string(typ) {
			t.Errorf("events.type stored as %q, want %q", raw, typ)
		}
		got, err := store.Event(ctx, e.ID)
		if err != nil || got.Type != typ {
			t.Errorf("Event(%d).Type = %q, %v; want %q", e.ID, got.Type, err, typ)
		}
	}
	if string(EventTypeBOTW) != "botw" || string(EventTypeSOTW) != "sotw" {
		t.Errorf("event type values changed: %q, %q", EventTypeBOTW, EventTypeSOTW)
	}

	sub := newPendingPBSubmission(t, store, "msg-1", 6000)
	assertStatus := func(want PBSubmissionStatus) {
		t.Helper()
		var raw string
		if err := store.db.QueryRowContext(ctx, `SELECT status FROM pb_submissions WHERE id = ?`, sub.ID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		if raw != string(want) {
			t.Errorf("pb_submissions.status stored as %q, want %q", raw, want)
		}
	}
	assertStatus("pending")
	if err := store.RejectPBSubmission(ctx, sub.ID, "admin", now); err != nil {
		t.Fatalf("reject: %v", err)
	}
	assertStatus("rejected")

	accepted := newPendingPBSubmission(t, store, "msg-2", 5000)
	if err := store.ApprovePBSubmissionWithRecord(ctx, accepted.ID, "admin", now, recordFor(accepted)); err != nil {
		t.Fatalf("approve: %v", err)
	}
	sub = accepted
	assertStatus("accepted")
}
