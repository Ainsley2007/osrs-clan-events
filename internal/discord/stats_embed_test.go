package discord

import (
	"strings"
	"testing"

	"osrs-events/internal/competition"
)

func TestBuildStatsEmbeds_UsesCodeBlockDescription(t *testing.T) {
	botw := []competition.EventStats{{
		WeekNumber: 12,
		MetricName: "Zulrah",
		AccountStats: []competition.AccountStat{
			{RSN: "mcainlsey", Gain: 1234},
		},
		Points: 12,
	}}
	sotw := []competition.EventStats{{
		WeekNumber: 12,
		MetricName: "Crafting",
		AccountStats: []competition.AccountStat{
			{RSN: "mcainlsey", Gain: 50000},
		},
		Points: 5,
	}}

	embeds := buildStatsEmbeds(botw, sotw)
	if len(embeds) != 2 {
		t.Fatalf("buildStatsEmbeds() returned %d embeds, want 2 (BOTW, SOTW)", len(embeds))
	}
	for i, embed := range embeds {
		if len(embed.Fields) != 0 {
			t.Errorf("buildStatsEmbeds()[%d] has %d fields, want 0", i, len(embed.Fields))
		}
		if !strings.HasPrefix(embed.Description, "```\n") || !strings.HasSuffix(embed.Description, "```") {
			t.Errorf("buildStatsEmbeds()[%d].Description = %q, want a code block", i, embed.Description)
		}
	}
	if !strings.Contains(embeds[0].Description, "Week 12 — Zulrah") {
		t.Errorf("buildStatsEmbeds()[0].Description is missing the week header; got:\n%s", embeds[0].Description)
	}
	if !strings.Contains(embeds[0].Description, "mcainlsey") {
		t.Errorf("buildStatsEmbeds()[0].Description is missing the account line; got:\n%s", embeds[0].Description)
	}
}

func TestBuildStatsEmbeds_StaysWithinEmbedLimit(t *testing.T) {
	botw := make([]competition.EventStats, 12)
	sotw := make([]competition.EventStats, 12)
	for i := range botw {
		botw[i] = competition.EventStats{
			WeekNumber: i + 1,
			MetricName: "Boss",
			AccountStats: []competition.AccountStat{
				{RSN: "Player", Gain: 100},
			},
			Points: 10,
		}
		sotw[i] = botw[i]
		sotw[i].MetricName = "Skill"
	}

	embeds := buildStatsEmbeds(botw, sotw)
	if len(embeds) > maxStatsEmbedsPerMessage {
		t.Fatalf("buildStatsEmbeds() returned %d embeds, want at most %d", len(embeds), maxStatsEmbedsPerMessage)
	}
	if len(embeds) != 2 {
		t.Errorf("buildStatsEmbeds(typical history) returned %d embeds, want 2", len(embeds))
	}
}

func TestBuildTypeStatsEmbedChunks_SplitsLongHistory(t *testing.T) {
	stats := make([]competition.EventStats, 80)
	for i := range stats {
		stats[i] = competition.EventStats{
			WeekNumber: i + 1,
			MetricName: "Very Long Boss Name For Padding",
			AccountStats: []competition.AccountStat{
				{RSN: "LongPlayerNameHere", Gain: 999999},
				{RSN: "AnotherAccount", Gain: 888888},
			},
			Points: 99,
		}
	}

	embeds := buildTypeStatsEmbedChunks("BOTW progress", stats, "KC", 0)
	if len(embeds) < 2 {
		t.Fatalf("buildTypeStatsEmbedChunks(long history) returned %d embeds, want at least 2", len(embeds))
	}
	for i, embed := range embeds {
		if len(embed.Description) > 4096 {
			t.Fatalf("embed %d description exceeds Discord limit: %d", i, len(embed.Description))
		}
		if !strings.Contains(embed.Title, "(") {
			t.Errorf("buildTypeStatsEmbedChunks()[%d].Title = %q, want a page number", i, embed.Title)
		}
	}
}

func TestFormatWeekSection(t *testing.T) {
	section := formatWeekSection(competition.EventStats{
		WeekNumber: 5,
		MetricName: "Vorkath",
		AccountStats: []competition.AccountStat{
			{RSN: "alt", Gain: 42},
		},
		Points: 3,
	}, "KC")

	if !strings.Contains(section, "Week 5 — Vorkath  (3 pts)") {
		t.Errorf("section = %q, want header %q", section, "Week 5 — Vorkath  (3 pts)")
	}
	if !strings.Contains(section, "alt") || !strings.Contains(section, "42") {
		t.Errorf("section = %q, want an account line for alt with 42", section)
	}
}
