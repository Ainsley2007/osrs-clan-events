package discord

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/services"
)

func TestRankPBLeaderboardPlaceRows_TiedFirstPlaceShowsFourPlayers(t *testing.T) {
	now := time.Now().UTC()
	records := []*database.PBRecord{
		{DisplayName: "Alice", TimeText: "01:00.00", TimeCentiseconds: 6000, UpdatedAt: now},
		{DisplayName: "Bob", TimeText: "01:00.00", TimeCentiseconds: 6000, UpdatedAt: now.Add(time.Minute)},
		{DisplayName: "Charlie", TimeText: "01:01.00", TimeCentiseconds: 6100, UpdatedAt: now.Add(2 * time.Minute)},
		{DisplayName: "Diana", TimeText: "01:02.00", TimeCentiseconds: 6200, UpdatedAt: now.Add(3 * time.Minute)},
	}

	rows := rankPBLeaderboardPlaceRows(records)
	if len(rows) != 4 {
		t.Fatalf("expected 4 visible rows, got %d", len(rows))
	}
	if rows[0].place != 1 || rows[1].place != 1 || rows[2].place != 2 || rows[3].place != 3 {
		t.Fatalf("unexpected place assignment: %+v", rows)
	}
	if rows[0].record.DisplayName != "Alice" || rows[1].record.DisplayName != "Bob" {
		t.Fatalf("expected Alice before Bob within first-place tie")
	}
}

func TestRankPBLeaderboardPlaceRows_AllTiedFirstShowsOnlyGold(t *testing.T) {
	now := time.Now().UTC()
	records := []*database.PBRecord{
		{DisplayName: "Alice", TimeCentiseconds: 6000, UpdatedAt: now},
		{DisplayName: "Bob", TimeCentiseconds: 6000, UpdatedAt: now.Add(time.Minute)},
		{DisplayName: "Charlie", TimeCentiseconds: 6000, UpdatedAt: now.Add(2 * time.Minute)},
	}

	rows := rankPBLeaderboardPlaceRows(records)
	if len(rows) != 3 {
		t.Fatalf("expected 3 visible rows, got %d", len(rows))
	}
	for _, row := range rows {
		if row.place != 1 {
			t.Fatalf("expected all rows to be first place, got place %d", row.place)
		}
	}
}

func TestBuildLeaderboardEmbed_SingleEntryShowsVacantSecondAndThird(t *testing.T) {
	service := &pbBoard{}
	category := &database.PBCategory{Slug: "vorkath", DisplayName: "Vorkath"}
	now := time.Now().UTC()
	records := []*database.PBRecord{
		{
			DisplayName:      "Alice",
			TimeText:         "01:00.00",
			TimeCentiseconds: 6000,
			ProofURL:         "https://proof-a",
			UpdatedAt:        now,
		},
	}

	embed := service.buildLeaderboardEmbed(category, records)
	desc := embed.Description
	if strings.Contains(desc, "No approved PBs yet.") {
		t.Fatalf("expected filled board, got empty message: %q", desc)
	}
	if !strings.Contains(desc, "🥈 - No record - Vacant") || !strings.Contains(desc, "🥉 - No record - Vacant") {
		t.Fatalf("expected vacant 2nd and 3rd lines, got %q", desc)
	}
	if strings.Count(desc, "🥇") != 1 {
		t.Fatalf("expected one gold row, got %q", desc)
	}
}

func TestBuildLeaderboardEmbed_TwoPlacesShowsVacantThirdOnly(t *testing.T) {
	service := &pbBoard{}
	category := &database.PBCategory{Slug: "vorkath", DisplayName: "Vorkath"}
	now := time.Now().UTC()
	records := []*database.PBRecord{
		{DisplayName: "Alice", TimeText: "01:00.00", TimeCentiseconds: 6000, ProofURL: "https://a", UpdatedAt: now},
		{DisplayName: "Bob", TimeText: "01:01.00", TimeCentiseconds: 6100, ProofURL: "https://b", UpdatedAt: now},
	}

	desc := service.buildLeaderboardEmbed(category, records).Description
	if !strings.Contains(desc, "🥉 - No record - Vacant") {
		t.Fatalf("expected vacant 3rd line, got %q", desc)
	}
	if strings.Contains(desc, "🥈 - No record - Vacant") {
		t.Fatalf("did not expect vacant 2nd line, got %q", desc)
	}
}

func TestBuildLeaderboardEmbed_EmptyBoardShowsNoVacantLines(t *testing.T) {
	service := &pbBoard{}
	category := &database.PBCategory{Slug: "vorkath", DisplayName: "Vorkath"}

	desc := service.buildLeaderboardEmbed(category, nil).Description
	if !strings.Contains(desc, "No approved PBs yet.") {
		t.Fatalf("expected empty board message, got %q", desc)
	}
	if strings.Contains(desc, "Vacant") {
		t.Fatalf("empty board should not show vacant lines, got %q", desc)
	}
}

func TestBuildLeaderboardEmbed_TiedFirstPlaceUsesDuplicateGoldMedals(t *testing.T) {
	service := &pbBoard{}
	category := &database.PBCategory{Slug: "inferno", DisplayName: "The Inferno"}
	now := time.Now().UTC()
	records := []*database.PBRecord{
		{DisplayName: "Alice", TimeText: "01:00.00", TimeCentiseconds: 6000, ProofURL: "https://proof-a", UpdatedAt: now},
		{DisplayName: "Bob", TimeText: "01:00.00", TimeCentiseconds: 6000, ProofURL: "https://proof-b", UpdatedAt: now.Add(time.Minute)},
		{DisplayName: "Charlie", TimeText: "01:01.00", TimeCentiseconds: 6100, ProofURL: "https://proof-c", UpdatedAt: now.Add(2 * time.Minute)},
		{DisplayName: "Diana", TimeText: "01:02.00", TimeCentiseconds: 6200, ProofURL: "https://proof-d", UpdatedAt: now.Add(3 * time.Minute)},
	}

	embed := service.buildLeaderboardEmbed(category, records)
	desc := embed.Description
	if strings.Count(desc, "🥇") != 2 {
		t.Fatalf("expected two gold medals, got description %q", desc)
	}
	if !strings.Contains(desc, "🥈") || !strings.Contains(desc, "🥉") {
		t.Fatalf("expected silver and bronze medals in description: %q", desc)
	}
}

func TestBuildLeaderboardEmbed_ShowsTopThreeFastest(t *testing.T) {
	service := &pbBoard{}
	category := &database.PBCategory{
		Slug:          "inferno",
		DisplayName:   "Inferno",
		EmbedImageURL: "https://oldschool.runescape.wiki/w/Inferno#/media/File:Inferno_logo.png",
	}

	now := time.Now().UTC()
	records := []*database.PBRecord{
		{DisplayName: "Charlie", TimeText: "01:05.50", TimeCentiseconds: 6550, UpdatedAt: now},
		{DisplayName: "Alpha", TimeText: "01:01.00", TimeCentiseconds: 6100, UpdatedAt: now},
		{DisplayName: "Bravo", TimeText: "01:03.20", TimeCentiseconds: 6320, UpdatedAt: now},
		{DisplayName: "Delta", TimeText: "01:10.00", TimeCentiseconds: 7000, UpdatedAt: now},
	}

	embed := service.buildLeaderboardEmbed(category, records)
	if embed == nil {
		t.Fatalf("embed is nil")
	}
	if embed.Thumbnail == nil || embed.Thumbnail.URL != category.EmbedImageURL {
		t.Fatalf("thumbnail url mismatch: got %+v", embed.Thumbnail)
	}
	if embed.Footer == nil || embed.Footer.Text != "Last updated" {
		t.Fatalf("expected last updated footer")
	}
	if embed.Timestamp == "" {
		t.Fatalf("expected embed timestamp")
	}

	desc := embed.Description
	if strings.Contains(desc, "<@") {
		t.Fatalf("leaderboard should not include mentions: %q", desc)
	}
	for _, name := range []string{"Alpha", "Bravo", "Charlie"} {
		if !strings.Contains(desc, name) {
			t.Fatalf("expected name %q in leaderboard: %q", name, desc)
		}
	}
	if strings.Contains(desc, "Delta") {
		t.Fatalf("expected 4th place player excluded from top-three places: %q", desc)
	}
	if !strings.Contains(desc, "[Proof](") {
		t.Fatalf("expected proof links in leaderboard: %q", desc)
	}
	if !(strings.Index(desc, "Alpha") < strings.Index(desc, "Bravo") &&
		strings.Index(desc, "Bravo") < strings.Index(desc, "Charlie")) {
		t.Fatalf("expected sorted order Alpha -> Bravo -> Charlie, got %q", desc)
	}
	for _, medal := range []string{"🥇", "🥈", "🥉"} {
		if !strings.Contains(desc, medal) {
			t.Fatalf("expected medal rank emoji %s in leaderboard: %q", medal, desc)
		}
	}
}

func TestAllLeaderboardGroups_SubmissionRulesFirst(t *testing.T) {
	store := &fakePBBoardStore{
		activeCategories: []*database.PBCategory{
			{Slug: "inferno", GroupName: "Minigames", GroupOrder: 1, DisplayOrder: 1},
		},
	}
	service := &pbBoard{store: store}

	groups, err := service.allLeaderboardGroups(context.Background())
	if err != nil {
		t.Fatalf("allLeaderboardGroups returned error: %v", err)
	}
	if len(groups) != 2 {
		t.Fatalf("expected rules + minigames groups, got %d", len(groups))
	}
	if !groups[0].RulesOnly || groups[0].Name != services.SubmissionRulesGroupName {
		t.Fatalf("expected submission rules first, got %#v", groups[0])
	}
	if groups[1].Name != "Minigames" {
		t.Fatalf("expected minigames second, got %s", groups[1].Name)
	}
}

func TestGroupActiveCategories_OrdersByGroupAndDisplay(t *testing.T) {
	store := &fakePBBoardStore{
		activeCategories: []*database.PBCategory{
			{Slug: "c3", GroupName: "B", GroupOrder: 2, DisplayOrder: 2},
			{Slug: "c2", GroupName: "A", GroupOrder: 1, DisplayOrder: 2},
			{Slug: "c1", GroupName: "A", GroupOrder: 1, DisplayOrder: 1},
		},
	}
	service := &pbBoard{store: store}

	groups, err := service.groupActiveCategories(context.Background())
	if err != nil {
		t.Fatalf("groupActiveCategories returned error: %v", err)
	}
	if len(groups) != 2 {
		t.Fatalf("expected 2 groups, got %d", len(groups))
	}
	if groups[0].Name != "A" || groups[1].Name != "B" {
		t.Fatalf("group order mismatch: got %s then %s", groups[0].Name, groups[1].Name)
	}
	if got := groups[0].Categories[0].Slug; got != "c1" {
		t.Fatalf("expected first category in group A to be c1, got %s", got)
	}
}

func TestBuildGroupEmbeds_IncludesEmptyCategoriesAndDynamicCount(t *testing.T) {
	store := &fakePBBoardStore{
		topRecordsBySlug: map[string][]*database.PBRecord{
			"inferno": {
				{DisplayName: "Alpha", TimeText: "01:00.00", TimeCentiseconds: 6000, ProofURL: "https://proof"},
			},
			"fight_caves": {},
		},
	}
	service := &pbBoard{store: store}

	categories := []*database.PBCategory{
		{Slug: "inferno", DisplayName: "The Inferno", EmbedImageURL: "https://img1"},
		{Slug: "fight_caves", DisplayName: "Fight Caves", EmbedImageURL: "https://img2"},
		{Slug: "new_mode", DisplayName: "New Mode", EmbedImageURL: "https://img3"},
	}

	embeds, err := service.buildGroupEmbeds(context.Background(), "g1", categories)
	if err != nil {
		t.Fatalf("buildGroupEmbeds returned error: %v", err)
	}
	if len(embeds) != 3 {
		t.Fatalf("expected 3 embeds for dynamic category count, got %d", len(embeds))
	}
	if !strings.Contains(embeds[1].Description, "No approved PBs yet.") {
		t.Fatalf("expected empty category description for fight_caves, got %q", embeds[1].Description)
	}
	if !strings.Contains(embeds[2].Description, "No approved PBs yet.") {
		t.Fatalf("expected empty category description for new_mode, got %q", embeds[2].Description)
	}
}

func TestBuildGroupBundleContent_UsesGroupNameHeader(t *testing.T) {
	service := &pbBoard{}
	if got := service.buildGroupBundleContent("Minigames"); got != "# Minigames" {
		t.Fatalf("expected markdown group header, got %q", got)
	}
	if got := service.buildGroupBundleContent("# Bosses"); got != "# Bosses" {
		t.Fatalf("expected existing markdown prefix preserved, got %q", got)
	}
}

// fakePBBoardStore serves fixed categories and records to pbBoard.
type fakePBBoardStore struct {
	activeCategories []*database.PBCategory
	topRecordsBySlug map[string][]*database.PBRecord
}

func (m *fakePBBoardStore) Guild(context.Context, string) (*database.Guild, error) {
	return nil, errors.New("not implemented")
}
func (m *fakePBBoardStore) ActivePBCategories(context.Context) ([]*database.PBCategory, error) {
	return m.activeCategories, nil
}
func (m *fakePBBoardStore) PBRecordsByCategory(_ context.Context, _ string, categorySlug string) ([]*database.PBRecord, error) {
	return m.topRecordsBySlug[categorySlug], nil
}
func (m *fakePBBoardStore) PBGroupBundleMessage(context.Context, string, string) (*database.PBLeaderboardMessage, error) {
	return nil, errors.New("not implemented")
}
func (m *fakePBBoardStore) UpsertPBGroupBundleMessage(context.Context, *database.PBLeaderboardMessage) error {
	return nil
}
func (m *fakePBBoardStore) ListPBGroupBundleMessagesByGuild(context.Context, string) ([]*database.PBLeaderboardMessage, error) {
	return nil, nil
}
func (m *fakePBBoardStore) DeletePBGroupBundleMessagesByGuild(context.Context, string) error {
	return nil
}
