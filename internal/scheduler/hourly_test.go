package scheduler

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
)

type mockHourlyStore struct {
	notifications   map[string]*database.MissingAccountNotification
	nextID          int64
	markDMSentCount int
}

func newMockHourlyStore() *mockHourlyStore {
	return &mockHourlyStore{
		notifications: make(map[string]*database.MissingAccountNotification),
		nextID:        1,
	}
}

func (m *mockHourlyStore) ExpiredActiveEvents(context.Context) ([]*database.Event, error) {
	return nil, nil
}
func (m *mockHourlyStore) PendingStartEvents(context.Context) ([]*database.Event, error) {
	return nil, nil
}
func (m *mockHourlyStore) SnapshotsByEvent(context.Context, int64) ([]*database.Snapshot, error) {
	return nil, nil
}
func (m *mockHourlyStore) AllActiveEvents(context.Context) ([]*database.Event, error) {
	return nil, nil
}
func (m *mockHourlyStore) Guild(context.Context, string) (*database.Guild, error) {
	return nil, nil
}
func (m *mockHourlyStore) ListGuildIDs(context.Context) ([]string, error) { return nil, nil }
func (m *mockHourlyStore) AllEventsByGuildAndType(context.Context, string, database.EventType) ([]*database.Event, error) {
	return nil, nil
}
func (m *mockHourlyStore) DeactivateEvent(context.Context, int64) error {
	return nil
}

func (m *mockHourlyStore) UpsertMissingAccountNotificationFailure(_ context.Context, notification *database.MissingAccountNotification) error {
	key := fmt.Sprintf("%d|%s", notification.AccountID, notification.GuildID)
	existing, ok := m.notifications[key]
	if ok && existing.ResolvedAt == nil {
		existing.LastFailedAt = notification.LastFailedAt
		existing.RSN = notification.RSN
		existing.DiscordUserID = notification.DiscordUserID
		return nil
	}

	copy := *notification
	copy.ID = m.nextID
	m.nextID++
	m.notifications[key] = &copy
	return nil
}

func (m *mockHourlyStore) PendingMissingAccountNotifications(context.Context) ([]*database.MissingAccountNotification, error) {
	var pending []*database.MissingAccountNotification
	for _, notification := range m.notifications {
		if notification.ResolvedAt == nil && notification.DMSentAt == nil {
			pending = append(pending, notification)
		}
	}
	return pending, nil
}

func (m *mockHourlyStore) MarkMissingAccountNotificationDMSent(_ context.Context, notificationID int64, sentAt time.Time) error {
	for _, notification := range m.notifications {
		if notification.ID == notificationID {
			t := sentAt
			notification.DMSentAt = &t
			m.markDMSentCount++
			return nil
		}
	}
	return nil
}

func (m *mockHourlyStore) ResolveMissingAccountNotification(_ context.Context, accountID int64, guildID string, resolvedAt time.Time) error {
	for _, notification := range m.notifications {
		if notification.AccountID == accountID && notification.GuildID == guildID && notification.ResolvedAt == nil {
			t := resolvedAt
			notification.ResolvedAt = &t
		}
	}
	return nil
}

func (m *mockHourlyStore) UnresolvedMissingAccountNotificationsByGuild(_ context.Context, guildID string) ([]*database.MissingAccountNotification, error) {
	var unresolved []*database.MissingAccountNotification
	for _, notification := range m.notifications {
		if notification.GuildID == guildID && notification.ResolvedAt == nil {
			unresolved = append(unresolved, notification)
		}
	}
	return unresolved, nil
}

func TestMissingAccounts_SendsDMOnlyOncePerUnresolvedState(t *testing.T) {
	store := newMockHourlyStore()
	s := &Scheduler{store: store, notifier: noopDiscord{}}
	now := time.Now().UTC()
	result := &competition.UpdateSnapshotsForEventsResult{
		FailedUpdates: []competition.FailedAccountUpdate{
			{
				AccountID:     1,
				DiscordUserID: "u1",
				RSN:           "MissingRSN",
				GuildID:       "g1",
				Error:         &osrs.PlayerNotFoundError{RSN: "MissingRSN"},
			},
		},
	}

	s.recordMissingAccounts(t.Context(), now, result)
	s.sendMissingAccountDMs(t.Context())
	s.recordMissingAccounts(t.Context(), now.Add(time.Hour), result)
	s.sendMissingAccountDMs(t.Context())

	if store.markDMSentCount != 1 {
		t.Errorf("two updates marked a DM sent %d times, want 1", store.markDMSentCount)
	}
}

// dmNotifier is a Notifier whose DMs fail with err and are counted.
type dmNotifier struct {
	noopDiscord
	err   error
	calls int
}

func (n *dmNotifier) SendAccountNotFoundDM(context.Context, *database.MissingAccountNotification) error {
	n.calls++
	return n.err
}

func TestMissingAccounts_DMFailures(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		wantCalls int // DM attempts over two hourly runs
	}{
		{"unreachable_user_is_not_retried", fmt.Errorf("%w: no mutual guilds", ErrDMUnreachable), 1},
		{"other_errors_are_retried", errors.New("discord 500"), 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := newMockHourlyStore()
			notifier := &dmNotifier{err: tt.err}
			s := &Scheduler{store: store, notifier: notifier}
			now := time.Now().UTC()
			result := &competition.UpdateSnapshotsForEventsResult{
				FailedUpdates: []competition.FailedAccountUpdate{{
					AccountID: 1, DiscordUserID: "u1", RSN: "MissingRSN", GuildID: "g1",
					Error: &osrs.PlayerNotFoundError{RSN: "MissingRSN"},
				}},
			}

			s.recordMissingAccounts(t.Context(), now, result)
			s.sendMissingAccountDMs(t.Context())
			s.recordMissingAccounts(t.Context(), now.Add(time.Hour), result)
			s.sendMissingAccountDMs(t.Context())

			if notifier.calls != tt.wantCalls {
				t.Errorf("SendAccountNotFoundDM called %d times over two runs, want %d", notifier.calls, tt.wantCalls)
			}
		})
	}
}

func TestMissingAccounts_ResolvesAfterSuccessfulFetch(t *testing.T) {
	store := newMockHourlyStore()
	s := &Scheduler{store: store, notifier: noopDiscord{}}
	now := time.Now().UTC()

	s.recordMissingAccounts(t.Context(), now, &competition.UpdateSnapshotsForEventsResult{
		FailedUpdates: []competition.FailedAccountUpdate{
			{
				AccountID:     2,
				DiscordUserID: "u2",
				RSN:           "OldRSN",
				GuildID:       "g1",
				Error:         &osrs.PlayerNotFoundError{RSN: "OldRSN"},
			},
		},
	})

	s.recordMissingAccounts(t.Context(), now.Add(time.Hour), &competition.UpdateSnapshotsForEventsResult{
		SuccessfulPairs: []competition.SuccessfulAccountUpdate{
			{AccountID: 2, GuildID: "g1"},
		},
	})

	unresolved, err := store.UnresolvedMissingAccountNotificationsByGuild(t.Context(), "g1")
	if err != nil {
		t.Fatalf("UnresolvedMissingAccountNotificationsByGuild() error = %v", err)
	}
	if len(unresolved) != 0 {
		t.Errorf("UnresolvedMissingAccountNotificationsByGuild() after a successful update returned %d, want 0", len(unresolved))
	}
}
