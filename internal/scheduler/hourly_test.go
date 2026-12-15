package scheduler

import (
	"context"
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

func TestProcessMissingAccountNotifications_SendsDMOnlyOncePerUnresolvedState(t *testing.T) {
	store := newMockHourlyStore()
	s := &Scheduler{store: store, notifier: noopNotifier{}}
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

	s.processMissingAccountNotifications(t.Context(), now, result)
	s.processMissingAccountNotifications(t.Context(), now.Add(time.Hour), result)

	if store.markDMSentCount != 1 {
		t.Errorf("processMissingAccountNotifications() twice marked a DM sent %d times, want 1", store.markDMSentCount)
	}
}

func TestProcessMissingAccountNotifications_ResolvesAfterSuccessfulFetch(t *testing.T) {
	store := newMockHourlyStore()
	s := &Scheduler{store: store, notifier: noopNotifier{}}
	now := time.Now().UTC()

	s.processMissingAccountNotifications(t.Context(), now, &competition.UpdateSnapshotsForEventsResult{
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

	s.processMissingAccountNotifications(t.Context(), now.Add(time.Hour), &competition.UpdateSnapshotsForEventsResult{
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
