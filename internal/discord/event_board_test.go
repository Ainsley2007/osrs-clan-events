package discord

import (
	"testing"

	"osrs-events/internal/database"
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
