package competition

import (
	"errors"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
)

var parkNow = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

// workFor builds fetch work for accounts named rsns, all in guild g1, with
// account IDs 1..n.
func workFor(rsns ...string) map[int64]*accountWork {
	event := &database.Event{ID: 1, GuildID: "g1"}
	work := make(map[int64]*accountWork)
	for i, rsn := range rsns {
		id := int64(i + 1)
		work[id] = &accountWork{
			account:   &database.Account{ID: id, RSN: rsn},
			snapshots: []snapData{{event: event}},
		}
	}
	return work
}

// missing returns an unresolved record for account id that has been failing
// since firstAgo and last failed lastAgo before parkNow.
func missing(id int64, rsn string, firstAgo, lastAgo time.Duration) *database.MissingAccountNotification {
	return &database.MissingAccountNotification{
		AccountID: id, GuildID: "g1", RSN: rsn,
		FirstFailedAt: parkNow.Add(-firstAgo), LastFailedAt: parkNow.Add(-lastAgo),
	}
}

func remaining(work map[int64]*accountWork) []string {
	var out []string
	for _, w := range work {
		out = append(out, w.account.RSN)
	}
	sort.Strings(out)
	return out
}

func TestParkAccounts(t *testing.T) {
	tests := []struct {
		name      string
		records   []*database.MissingAccountNotification
		want      []string // accounts left to fetch
		wantParks int
	}{
		{
			name:      "failing_for_three_days_is_parked",
			records:   []*database.MissingAccountNotification{missing(1, "a", 72*time.Hour, time.Hour)},
			want:      []string{"b", "c"},
			wantParks: 1,
		},
		{
			name:    "failing_for_a_day_is_still_fetched",
			records: []*database.MissingAccountNotification{missing(1, "a", 24*time.Hour, time.Hour)},
			want:    []string{"a", "b", "c"},
		},
		{
			name:    "daily_recheck_is_due",
			records: []*database.MissingAccountNotification{missing(1, "a", 72*time.Hour, 25*time.Hour)},
			want:    []string{"a", "b", "c"},
		},
		{
			name:    "renamed_account_is_fetched",
			records: []*database.MissingAccountNotification{missing(1, "old name", 72*time.Hour, time.Hour)},
			want:    []string{"a", "b", "c"},
		},
		{
			name: "parking_most_of_a_guild_looks_like_an_outage",
			records: []*database.MissingAccountNotification{
				missing(1, "a", 72*time.Hour, time.Hour),
				missing(2, "b", 72*time.Hour, time.Hour),
			},
			want: []string{"a", "b", "c"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeSnapshotStoreForFromStats{unresolved: map[string][]*database.MissingAccountNotification{"g1": tt.records}}
			svc := NewSnapshotService(store, nil, nil)
			work := workFor("a", "b", "c")

			parked := svc.parkAccounts(t.Context(), work, parkNow)

			if diff := cmp.Diff(tt.want, remaining(work)); diff != "" {
				t.Errorf("parkAccounts() left to fetch mismatch (-want +got):\n%s", diff)
			}
			if len(parked) != tt.wantParks {
				t.Errorf("parkAccounts() returned %d parked accounts, want %d", len(parked), tt.wantParks)
			}
		})
	}
}

func TestParkAccountsNeedsEveryGuild(t *testing.T) {
	work := workFor("a", "b", "c", "d", "e")
	// Account 1 is also in g2, where it is not missing.
	work[1].snapshots = append(work[1].snapshots, snapData{event: &database.Event{ID: 2, GuildID: "g2"}})
	store := &fakeSnapshotStoreForFromStats{unresolved: map[string][]*database.MissingAccountNotification{
		"g1": {missing(1, "a", 72*time.Hour, time.Hour)},
	}}
	svc := NewSnapshotService(store, nil, nil)

	if parked := svc.parkAccounts(t.Context(), work, parkNow); len(parked) != 0 {
		t.Errorf("parkAccounts() = %+v, want nothing parked while g2 still tracks the account", parked)
	}
}

func TestParkAccountsStoreError(t *testing.T) {
	store := &fakeSnapshotStoreForFromStats{unresolvedErr: errors.New("database is locked")}
	var logs []string
	svc := NewSnapshotService(store, nil, loggerFunc(func(format string, v ...any) { logs = append(logs, fmt.Sprintf(format, v...)) }))
	work := workFor("a", "b", "c")

	if parked := svc.parkAccounts(t.Context(), work, parkNow); len(parked) != 0 {
		t.Errorf("parkAccounts() with a store error = %+v, want nothing parked", parked)
	}
	if len(logs) != 1 {
		t.Errorf("parkAccounts() with a store error logged %q, want one line", logs)
	}
}

type loggerFunc func(format string, v ...any)

func (f loggerFunc) Printf(format string, v ...any) { f(format, v...) }
