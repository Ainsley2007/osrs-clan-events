package discord

import (
	"context"
	"fmt"
	"testing"

	"osrs-events/internal/database"
)

type mockInitializerPBStore struct {
	categories []*database.PBCategory
	states     []*database.PBLeaderboardMessage
}

func (m *mockInitializerPBStore) Guild(context.Context, string) (*database.Guild, error) {
	return nil, fmt.Errorf("not implemented")
}
func (m *mockInitializerPBStore) SaveGuild(context.Context, *database.Guild) error {
	return fmt.Errorf("not implemented")
}
func (m *mockInitializerPBStore) ActiveEvent(context.Context, string, database.EventType) (*database.Event, error) {
	return nil, fmt.Errorf("not implemented")
}
func (m *mockInitializerPBStore) ActivePBCategories(context.Context) ([]*database.PBCategory, error) {
	return m.categories, nil
}
func (m *mockInitializerPBStore) ListPBGroupBundleMessagesByGuild(context.Context, string) ([]*database.PBLeaderboardMessage, error) {
	return m.states, nil
}

type mockPBBundleRefresher struct {
	globalRebuildCalls int
	refreshAllCalls    int
}

func (m *mockPBBundleRefresher) GlobalRebuildGroupBundles(context.Context, string) error {
	m.globalRebuildCalls++
	return nil
}

func (m *mockPBBundleRefresher) RefreshAllGroupBundles(context.Context, string) error {
	m.refreshAllCalls++
	return nil
}

func TestEnsurePBLeaderboardMessages_GlobalRebuildWhenGroupStateMissing(t *testing.T) {
	store := &mockInitializerPBStore{
		categories: []*database.PBCategory{
			{Slug: "inferno", GroupName: "Minigames"},
		},
	}
	refresher := &mockPBBundleRefresher{}
	initializer := &guildInitializer{
		store:     store,
		pbService: refresher,
	}

	modified, err := initializer.ensurePBLeaderboardMessages(t.Context(), &database.Guild{
		GuildID:                "g1",
		PBLeaderboardChannelID: "channel-1",
	})
	if err != nil {
		t.Fatalf("ensurePBLeaderboardMessages() error = %v", err)
	}
	if !modified {
		t.Error("ensurePBLeaderboardMessages(missing group message) modified = false, want true")
	}
	if refresher.globalRebuildCalls != 1 {
		t.Errorf("ensurePBLeaderboardMessages() rebuilt the board %d times, want 1", refresher.globalRebuildCalls)
	}
	if refresher.refreshAllCalls != 0 {
		t.Errorf("ensurePBLeaderboardMessages() refreshed all leaderboards %d times, want 0 after a rebuild", refresher.refreshAllCalls)
	}
}
