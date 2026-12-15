package discord

import (
	"strings"
	"testing"

	"osrs-events/internal/database"

	"github.com/google/go-cmp/cmp"
)

func TestBuildBossDisplayName(t *testing.T) {
	// This table verifies that the boss display name is always derived
	// from the configured BossesToTrack list, falling back to MetricJSONID
	// when that list is empty or invalid.
	tests := []struct {
		name       string
		event      *database.Event
		wantOutput string
	}{
		{
			name: "invalid_json_falls_back_to_metric_name",
			event: &database.Event{
				MetricJSONID:  "Vorkath",
				BossesToTrack: "not-json",
			},
			wantOutput: "Vorkath",
		},
		{
			name: "single_boss_returns_the_only_entry",
			event: &database.Event{
				MetricJSONID:  "Ignored",
				BossesToTrack: `["Zulrah"]`,
			},
			wantOutput: "Zulrah",
		},
		{
			name: "multiple_bosses_are_joined_with_plus_signs",
			event: &database.Event{
				MetricJSONID:  "Ignored",
				BossesToTrack: `["Dagannoth Prime","Dagannoth Rex","Dagannoth Supreme"]`,
			},
			wantOutput: "Dagannoth Prime + Dagannoth Rex + Dagannoth Supreme",
		},
		{
			name: "empty_boss_list_falls_back_to_metric_name",
			event: &database.Event{
				MetricJSONID:  "Kal'gerion demon",
				BossesToTrack: `[]`,
			},
			wantOutput: "Kal'gerion demon",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := buildBossDisplayName(test.event)
			if got != test.wantOutput {
				t.Errorf("buildBossDisplayName(%+v) = %q, want %q", test.event, got, test.wantOutput)
			}
		})
	}
}

func TestAssignRanksWithTies(t *testing.T) {
	// This table validates tie handling: entries with the same points
	// share the same rank, and the next rank skips ahead accordingly.
	tests := []struct {
		name      string
		points    []int
		wantRanks []int
	}{
		{
			name:      "unique_points_get_sequential_ranks",
			points:    []int{100, 90, 80},
			wantRanks: []int{1, 2, 3},
		},
		{
			name:      "ties_share_the_same_rank",
			points:    []int{100, 100, 90, 80, 80},
			wantRanks: []int{1, 1, 3, 4, 4},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			entries := make([]leaderboardEntry, 0, len(test.points))
			for _, pts := range test.points {
				entries = append(entries, leaderboardEntry{TotalPoints: pts})
			}

			assignRanks(entries)

			var gotPoints, gotRanks []int
			for _, e := range entries {
				gotPoints = append(gotPoints, e.TotalPoints)
				gotRanks = append(gotRanks, e.CurrentRank)
			}
			if diff := cmp.Diff(test.points, gotPoints); diff != "" {
				t.Errorf("assignRanks(%v) changed the points (-want +got):\n%s", test.points, diff)
			}
			if diff := cmp.Diff(test.wantRanks, gotRanks); diff != "" {
				t.Errorf("assignRanks(%v) ranks mismatch (-want +got):\n%s", test.points, diff)
			}
		})
	}
}

func TestFormatOverallEntryLine(t *testing.T) {
	// Main line never contains "gained"; that is on a separate line for SOTW.
	line := formatOverallEntryLine("**1.**", leaderboardEntry{
		DiscordID: "123", TotalPoints: 100, TotalGain: 50000, AccountCount: 1,
	})
	if strings.Contains(line, "gained") {
		t.Errorf("formatOverallEntryLine() = %q, want no \"gained\" (it goes on its own line)", line)
	}
	if !strings.Contains(line, "100") || !strings.Contains(line, "<@123>") {
		t.Errorf("formatOverallEntryLine() = %q, want the points and the <@123> mention", line)
	}
}

func TestFormatOverallEntryGainedLine(t *testing.T) {
	tests := []struct {
		name         string
		entry        leaderboardEntry
		eventType    database.EventType
		wantNonEmpty bool
		wantSubstr   string
	}{
		{
			name:         "sotw_with_total_gain_returns_XP_line",
			entry:        leaderboardEntry{TotalGain: 50000},
			eventType:    "sotw",
			wantNonEmpty: true,
			wantSubstr:   "50,000 total XP gained",
		},
		{
			name:         "botw_with_total_gain_returns_empty",
			entry:        leaderboardEntry{TotalGain: 1000},
			eventType:    "botw",
			wantNonEmpty: false,
		},
		{
			name:         "sotw_with_zero_gain_returns_empty",
			entry:        leaderboardEntry{TotalGain: 0},
			eventType:    "sotw",
			wantNonEmpty: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := formatOverallEntryGainedLine(tt.entry, tt.eventType)
			if tt.wantNonEmpty {
				if got == "" {
					t.Fatalf("formatOverallEntryGainedLine() = %q, want a line", got)
				}
				if tt.wantSubstr != "" && !strings.Contains(got, tt.wantSubstr) {
					t.Errorf("formatOverallEntryGainedLine() = %q, want it to contain %q", got, tt.wantSubstr)
				}
			} else if got != "" {
				t.Errorf("formatOverallEntryGainedLine() = %q, want \"\"", got)
			}
		})
	}
}
