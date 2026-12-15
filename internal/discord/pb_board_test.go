package discord

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/pb"

	"github.com/google/go-cmp/cmp"
)

func TestRankPBLeaderboardPlaceRows_TiedFirstPlaceShowsFourPlayers(t *testing.T) {
	now := time.Now().UTC()
	records := []*database.PBRecord{
		{DisplayName: "Alice", TimeText: "01:00.00", TimeCentiseconds: 6000, UpdatedAt: now},
		{DisplayName: "Bob", TimeText: "01:00.00", TimeCentiseconds: 6000, UpdatedAt: now.Add(time.Minute)},
		{DisplayName: "Charlie", TimeText: "01:01.00", TimeCentiseconds: 6100, UpdatedAt: now.Add(2 * time.Minute)},
		{DisplayName: "Diana", TimeText: "01:02.00", TimeCentiseconds: 6200, UpdatedAt: now.Add(3 * time.Minute)},
	}

	got := placeNames(rankPBLeaderboardPlaceRows(records))
	want := []string{"1 Alice", "1 Bob", "2 Charlie", "3 Diana"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("rankPBLeaderboardPlaceRows() mismatch (-want +got):\n%s", diff)
	}
}

func TestRankPBLeaderboardPlaceRows_AllTiedFirstShowsOnlyGold(t *testing.T) {
	now := time.Now().UTC()
	records := []*database.PBRecord{
		{DisplayName: "Alice", TimeCentiseconds: 6000, UpdatedAt: now},
		{DisplayName: "Bob", TimeCentiseconds: 6000, UpdatedAt: now.Add(time.Minute)},
		{DisplayName: "Charlie", TimeCentiseconds: 6000, UpdatedAt: now.Add(2 * time.Minute)},
	}

	got := placeNames(rankPBLeaderboardPlaceRows(records))
	want := []string{"1 Alice", "1 Bob", "1 Charlie"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("rankPBLeaderboardPlaceRows() mismatch (-want +got):\n%s", diff)
	}
}

func TestBuildLeaderboardEmbed_SingleEntryShowsVacantSecondAndThird(t *testing.T) {
	board := &pbBoard{}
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

	embed := board.buildLeaderboardEmbed(category, records)
	desc := embed.Description
	if strings.Contains(desc, "No approved PBs yet.") {
		t.Errorf("buildLeaderboardEmbed(1 record).Description = %q, want no empty-board message", desc)
	}
	if !strings.Contains(desc, "🥈 - No record - Vacant") || !strings.Contains(desc, "🥉 - No record - Vacant") {
		t.Errorf("buildLeaderboardEmbed(1 record).Description = %q, want vacant 2nd and 3rd lines", desc)
	}
	if strings.Count(desc, "🥇") != 1 {
		t.Errorf("buildLeaderboardEmbed(1 record).Description = %q, want one gold row", desc)
	}
}

func TestBuildLeaderboardEmbed_TwoPlacesShowsVacantThirdOnly(t *testing.T) {
	board := &pbBoard{}
	category := &database.PBCategory{Slug: "vorkath", DisplayName: "Vorkath"}
	now := time.Now().UTC()
	records := []*database.PBRecord{
		{DisplayName: "Alice", TimeText: "01:00.00", TimeCentiseconds: 6000, ProofURL: "https://a", UpdatedAt: now},
		{DisplayName: "Bob", TimeText: "01:01.00", TimeCentiseconds: 6100, ProofURL: "https://b", UpdatedAt: now},
	}

	desc := board.buildLeaderboardEmbed(category, records).Description
	if !strings.Contains(desc, "🥉 - No record - Vacant") {
		t.Errorf("buildLeaderboardEmbed(2 records).Description = %q, want a vacant 3rd line", desc)
	}
	if strings.Contains(desc, "🥈 - No record - Vacant") {
		t.Errorf("buildLeaderboardEmbed(2 records).Description = %q, want no vacant 2nd line", desc)
	}
}

func TestBuildLeaderboardEmbed_EmptyBoardShowsNoVacantLines(t *testing.T) {
	board := &pbBoard{}
	category := &database.PBCategory{Slug: "vorkath", DisplayName: "Vorkath"}

	desc := board.buildLeaderboardEmbed(category, nil).Description
	if !strings.Contains(desc, "No approved PBs yet.") {
		t.Errorf("buildLeaderboardEmbed(nil).Description = %q, want the empty-board message", desc)
	}
	if strings.Contains(desc, "Vacant") {
		t.Errorf("buildLeaderboardEmbed(nil).Description = %q, want no vacant lines", desc)
	}
}

func TestBuildLeaderboardEmbed_TiedFirstPlaceUsesDuplicateGoldMedals(t *testing.T) {
	board := &pbBoard{}
	category := &database.PBCategory{Slug: "inferno", DisplayName: "The Inferno"}
	now := time.Now().UTC()
	records := []*database.PBRecord{
		{DisplayName: "Alice", TimeText: "01:00.00", TimeCentiseconds: 6000, ProofURL: "https://proof-a", UpdatedAt: now},
		{DisplayName: "Bob", TimeText: "01:00.00", TimeCentiseconds: 6000, ProofURL: "https://proof-b", UpdatedAt: now.Add(time.Minute)},
		{DisplayName: "Charlie", TimeText: "01:01.00", TimeCentiseconds: 6100, ProofURL: "https://proof-c", UpdatedAt: now.Add(2 * time.Minute)},
		{DisplayName: "Diana", TimeText: "01:02.00", TimeCentiseconds: 6200, ProofURL: "https://proof-d", UpdatedAt: now.Add(3 * time.Minute)},
	}

	embed := board.buildLeaderboardEmbed(category, records)
	desc := embed.Description
	if strings.Count(desc, "🥇") != 2 {
		t.Errorf("buildLeaderboardEmbed(tied first).Description = %q, want two gold medals", desc)
	}
	if !strings.Contains(desc, "🥈") || !strings.Contains(desc, "🥉") {
		t.Errorf("buildLeaderboardEmbed(tied first).Description = %q, want silver and bronze medals", desc)
	}
}

func TestBuildLeaderboardEmbed_ShowsTopThreeFastest(t *testing.T) {
	board := &pbBoard{}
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

	embed := board.buildLeaderboardEmbed(category, records)
	if embed == nil {
		t.Fatal("buildLeaderboardEmbed() = nil, want an embed")
	}
	if embed.Thumbnail == nil || embed.Thumbnail.URL != category.EmbedImageURL {
		t.Errorf("buildLeaderboardEmbed().Thumbnail = %+v, want URL %q", embed.Thumbnail, category.EmbedImageURL)
	}
	if embed.Footer == nil || embed.Footer.Text != "Last updated" {
		t.Errorf("buildLeaderboardEmbed().Footer = %+v, want text %q", embed.Footer, "Last updated")
	}
	if embed.Timestamp == "" {
		t.Error("buildLeaderboardEmbed().Timestamp is empty, want a timestamp")
	}

	desc := embed.Description
	if strings.Contains(desc, "<@") {
		t.Errorf("buildLeaderboardEmbed().Description = %q, want no user mentions", desc)
	}
	for _, name := range []string{"Alpha", "Bravo", "Charlie"} {
		if !strings.Contains(desc, name) {
			t.Errorf("buildLeaderboardEmbed().Description = %q, want it to contain %q", desc, name)
		}
	}
	if strings.Contains(desc, "Delta") {
		t.Errorf("buildLeaderboardEmbed().Description = %q, want 4th place (Delta) left out", desc)
	}
	if !strings.Contains(desc, "[Proof](") {
		t.Errorf("buildLeaderboardEmbed().Description = %q, want proof links", desc)
	}
	if !(strings.Index(desc, "Alpha") < strings.Index(desc, "Bravo") &&
		strings.Index(desc, "Bravo") < strings.Index(desc, "Charlie")) {
		t.Errorf("buildLeaderboardEmbed().Description = %q, want order Alpha, Bravo, Charlie", desc)
	}
	for _, medal := range []string{"🥇", "🥈", "🥉"} {
		if !strings.Contains(desc, medal) {
			t.Errorf("buildLeaderboardEmbed().Description = %q, want medal %s", desc, medal)
		}
	}
}

// placeNames renders ranked rows as "place name" for comparison.
func placeNames(rows []pbLeaderboardRow) []string {
	var out []string
	for _, r := range rows {
		out = append(out, fmt.Sprintf("%d %s", r.place, r.record.DisplayName))
	}
	return out
}

func TestAllLeaderboardGroups_SubmissionRulesFirst(t *testing.T) {
	store := &fakePBBoardStore{
		activeCategories: []*database.PBCategory{
			{Slug: "inferno", GroupName: "Minigames", GroupOrder: 1, DisplayOrder: 1},
		},
	}
	board := &pbBoard{store: store}

	groups, err := board.allLeaderboardGroups(t.Context())
	if err != nil {
		t.Fatalf("allLeaderboardGroups() error = %v", err)
	}
	if len(groups) != 2 {
		t.Fatalf("allLeaderboardGroups() returned %d groups, want 2 (rules, Minigames)", len(groups))
	}
	if !groups[0].RulesOnly || groups[0].Name != pb.SubmissionRulesGroupName {
		t.Errorf("allLeaderboardGroups()[0] = %+v, want the submission rules group", groups[0])
	}
	if got, want := groups[1].Name, "Minigames"; got != want {
		t.Errorf("allLeaderboardGroups()[1].Name = %q, want %q", got, want)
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
	board := &pbBoard{store: store}

	groups, err := board.groupActiveCategories(t.Context())
	if err != nil {
		t.Fatalf("groupActiveCategories() error = %v", err)
	}
	var got []string
	for _, g := range groups {
		for _, c := range g.Categories {
			got = append(got, g.Name+"/"+c.Slug)
		}
	}
	if diff := cmp.Diff([]string{"A/c1", "A/c2", "B/c3"}, got); diff != "" {
		t.Errorf("groupActiveCategories() mismatch (-want +got):\n%s", diff)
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
	board := &pbBoard{store: store}

	categories := []*database.PBCategory{
		{Slug: "inferno", DisplayName: "The Inferno", EmbedImageURL: "https://img1"},
		{Slug: "fight_caves", DisplayName: "Fight Caves", EmbedImageURL: "https://img2"},
		{Slug: "new_mode", DisplayName: "New Mode", EmbedImageURL: "https://img3"},
	}

	embeds, err := board.buildGroupEmbeds(t.Context(), "g1", categories)
	if err != nil {
		t.Fatalf("buildGroupEmbeds() error = %v", err)
	}
	if len(embeds) != 3 {
		t.Fatalf("buildGroupEmbeds() returned %d embeds, want 3 (one per category)", len(embeds))
	}
	if !strings.Contains(embeds[1].Description, "No approved PBs yet.") {
		t.Errorf("buildGroupEmbeds()[1] (fight_caves).Description = %q, want the empty-board message", embeds[1].Description)
	}
	if !strings.Contains(embeds[2].Description, "No approved PBs yet.") {
		t.Errorf("buildGroupEmbeds()[2] (new_mode).Description = %q, want the empty-board message", embeds[2].Description)
	}
}

func TestBuildGroupBundleContent_UsesGroupNameHeader(t *testing.T) {
	board := &pbBoard{}
	if got := board.buildGroupBundleContent("Minigames"); got != "# Minigames" {
		t.Errorf("buildGroupBundleContent(%q) = %q, want %q", "Minigames", got, "# Minigames")
	}
	if got := board.buildGroupBundleContent("# Bosses"); got != "# Bosses" {
		t.Errorf("buildGroupBundleContent(%q) = %q, want %q", "# Bosses", got, "# Bosses")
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
