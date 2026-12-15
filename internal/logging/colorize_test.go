package logging

import (
	"strings"
	"testing"
)

func TestColorizeLine_scheduler(t *testing.T) {
	cases := []struct {
		line    string
		plain   bool // if true, want no ANSI codes
		contain string
	}{
		{"[Guild 1] Starting rollover (2 events: botw, sotw)", false, "Starting rollover"},
		{"[Guild 1] Rollover commit complete (2 events)", false, "Rollover commit"},
		{"[Guild 1] Deferring rollover: transient snapshot failures (429/5xx)", false, "Deferring"},
		{"[Guild 1] CRITICAL: failed to commit new sotw event: boom", false, "CRITICAL"},
		{"Starting scheduler...", false, "Starting scheduler"},
		{"Hourly snapshot update: 12 unique accounts, 2 events across 1 guilds, completed in 1.2s", false, "Hourly snapshot"},
		{"Updating snapshots for 2 active events", false, "Updating snapshots"},
		{"Error getting expired active events: timeout", false, "Error getting"},
		{"Found 1 expired active events to process on startup", false, "expired"},
		{"Completion checker stopped", false, "stopped"},
	}

	for _, tc := range cases {
		got := colorizeLine(tc.line)
		if tc.plain {
			if got != tc.line {
				t.Errorf("colorizeLine(%q) = %q, want it unchanged", tc.line, got)
			}
			continue
		}
		if got == tc.line {
			t.Errorf("colorizeLine(%q) returned it unchanged, want color", tc.line)
		}
		if !strings.Contains(got, tc.contain) {
			t.Errorf("colorizeLine(%q) = %q, want it to contain %q", tc.line, got, tc.contain)
		}
		if !strings.Contains(got, "\033[") {
			t.Errorf("colorizeLine(%q) = %q, want ANSI codes", tc.line, got)
		}
	}
}

func TestColorizeLine_guild(t *testing.T) {
	got := colorizeLine("[Guild 1] Renamed category 123 to ╔═══SOTW - Crafting═══╗")
	if got == "" || !strings.Contains(got, "Renamed category") {
		t.Errorf("colorizeLine(rename line) = %q, want it to keep \"Renamed category\"", got)
	}
}

func TestHighlight_multiline(t *testing.T) {
	plain := "Starting scheduler...\n[Guild 1] Starting rollover (2 events: botw, sotw)"
	got := highlight(plain, true)
	if !strings.Contains(got, "\033[") {
		t.Errorf("highlight(multiline, true) has no ANSI codes; got:\n%s", got)
	}
}
