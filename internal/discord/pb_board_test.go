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

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"
)

func TestRankBoard_TiedFirstPlaceShowsFourPlayers(t *testing.T) {
	now := time.Now().UTC()
	records := []*database.PBRecord{
		{DisplayName: "Alice", TimeText: "01:00.00", TimeCentiseconds: 6000, UpdatedAt: now},
		{DisplayName: "Bob", TimeText: "01:00.00", TimeCentiseconds: 6000, UpdatedAt: now.Add(time.Minute)},
		{DisplayName: "Charlie", TimeText: "01:01.00", TimeCentiseconds: 6100, UpdatedAt: now.Add(2 * time.Minute)},
		{DisplayName: "Diana", TimeText: "01:02.00", TimeCentiseconds: 6200, UpdatedAt: now.Add(3 * time.Minute)},
	}

	got := placeNames(pb.RankBoard(records))
	want := []string{"1 Alice", "1 Bob", "2 Charlie", "3 Diana"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("pb.RankBoard() mismatch (-want +got):\n%s", diff)
	}
}

func TestRankBoard_AllTiedFirstShowsOnlyGold(t *testing.T) {
	now := time.Now().UTC()
	records := []*database.PBRecord{
		{DisplayName: "Alice", TimeCentiseconds: 6000, UpdatedAt: now},
		{DisplayName: "Bob", TimeCentiseconds: 6000, UpdatedAt: now.Add(time.Minute)},
		{DisplayName: "Charlie", TimeCentiseconds: 6000, UpdatedAt: now.Add(2 * time.Minute)},
	}

	got := placeNames(pb.RankBoard(records))
	want := []string{"1 Alice", "1 Bob", "1 Charlie"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("pb.RankBoard() mismatch (-want +got):\n%s", diff)
	}
}

func TestBuildLeaderboardEmbed(t *testing.T) {
	record := func(name, timeText string, centis int64) *database.PBRecord {
		return &database.PBRecord{DisplayName: name, TimeText: timeText, TimeCentiseconds: centis, ProofURL: "https://proof/" + strings.ToLower(name[:1])}
	}
	for _, tt := range []struct {
		name    string
		records []*database.PBRecord
		want    string
	}{
		{"nobody", nil, "Nobody yet. Send in yours with `/submit-pb`"},
		{"one", []*database.PBRecord{record("Ada, Bram", "01:50.00", 11000)}, "🥇 **01:50.00** · Ada, Bram · [proof](https://proof/a)\n🥈 nobody yet\n🥉 nobody yet"},
		{"a name with formatting", []*database.PBRecord{record("a_b*c`", "01:00.00", 6000)}, "🥇 **01:00.00** · a\\_b\\*c\\` · [proof](https://proof/a)\n🥈 nobody yet\n🥉 nobody yet"},
		{"a shared place, and a fourth", []*database.PBRecord{record("Cleo", "01:01.00", 6100), record("Ada", "01:00.00", 6000), record("Emma", "01:03.00", 6300), record("Bram", "01:00.00", 6000), record("Dirk", "01:02.00", 6200)},
			"🥇 **01:00.00** · Ada · [proof](https://proof/a)\n🥇 **01:00.00** · Bram · [proof](https://proof/b)\n" +
				"🥈 **01:01.00** · Cleo · [proof](https://proof/c)\n🥉 **01:02.00** · Dirk · [proof](https://proof/d)"},
	} {
		got := (&pbBoard{}).buildLeaderboardEmbed(&database.PBCategory{DisplayName: "TFA Duo", EmbedImageURL: "https://img"}, tt.records)
		want := &discordgo.MessageEmbed{Title: "TFA Duo", Description: tt.want, Color: 0xF97316, Thumbnail: &discordgo.MessageEmbedThumbnail{URL: "https://img"}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("%s (-want +got):\n%s", tt.name, diff)
		}
	}
}

func TestRulesCard(t *testing.T) {
	want := &discordgo.MessageEmbed{Color: 0x3B82F6, Description: "Send in a PB with `/submit-pb`: the category, a screenshot, your time and, for a team, your teammates.\n" + `
**1.** You were in the clan when you got it.
**2.** A team has clan members only. If someone leaves later, the PB stays as long as most of the team is still in the clan.
**3.** The screenshot is full-screen. It shows your account name and the time, and for a team also who took part.
**4.** Turn on Precise Timing in the game. Without it, fill in the slowest time it can be: 58.8 and not 58.2.
**5.** For a raid the total time counts, as the game announces it.

**Points:** 1st, 2nd or 3rd place gives 3,000 / 2,000 / 1,000 to everyone on the team. Once per category per quarter.`}
	if diff := cmp.Diff(want, (&pbBoard{}).buildSubmissionRulesEmbed()); diff != "" {
		t.Errorf("rules (-want +got):\n%s", diff)
	}
}

// The version before called them Submission Rules, also in the database.
func TestRulesMessageOfTheVersionBeforeIsEdited(t *testing.T) {
	b, server := newServerBot(t)
	b.mustInitialize(t)
	rules := server.channelNamed(pbLeaderboardName).messages[0]
	rules.content, rules.embeds[0].Title = "# Submission Rules", "Submission Rules"
	messages := len(server.channelNamed(pbLeaderboardName).messages)
	server.made = nil
	b.mustInitialize(t)
	if rules.content != "# PB rules" || rules.embeds[0].Title != "" || !strings.HasPrefix(rules.embeds[0].Description, "Send in a PB with ") {
		t.Errorf("rules message = %q, %+v, want the new text", rules.content, rules.embeds[0])
	}
	if got := len(server.channelNamed(pbLeaderboardName).messages); got != messages || len(server.made) != 0 {
		t.Errorf("%d messages, %q made, want the %d that were there", got, server.made, messages)
	}
	state, err := b.store.PBGroupBundleMessage(t.Context(), "g1", "Submission Rules")
	if err != nil || state.MessageID != rules.id {
		t.Errorf("stored rules message = %+v, %v", state, err)
	}
}

// placeNames renders ranked rows as "place name" for comparison.
func placeNames(rows []pb.PlacedRecord) []string {
	var out []string
	for _, r := range rows {
		out = append(out, fmt.Sprintf("%d %s", r.Place, r.Record.DisplayName))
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
	if !strings.Contains(embeds[1].Description, "Nobody yet. Send in yours") {
		t.Errorf("buildGroupEmbeds()[1] (fight_caves).Description = %q, want the empty-board message", embeds[1].Description)
	}
	if !strings.Contains(embeds[2].Description, "Nobody yet. Send in yours") {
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
