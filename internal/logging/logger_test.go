package logging

import (
	"bytes"
	"log"
	"regexp"
	"strings"
	"testing"
)

func TestLoggerWritesConsoleAndFile(t *testing.T) {
	var console, file bytes.Buffer
	l := newLogger(&console, &file, true)
	std := log.New(l.StdWriter(), "", 0)

	std.Printf("Failed to update leaderboard: %v", "timeout")
	std.Print("") // empty lines are dropped
	l.Printf("plain %d", 7)

	stamp := `\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} `
	wantFile := regexp.MustCompile("^" + stamp + "Failed to update leaderboard: timeout\n" + stamp + "plain 7\n$")
	if !wantFile.MatchString(file.String()) {
		t.Errorf("file output = %q, want two timestamped plain lines", file.String())
	}
	if !strings.Contains(console.String(), ansiRed+"Failed to update leaderboard: timeout"+ansiReset) {
		t.Errorf("console output = %q, want the failure in red", console.String())
	}
	if strings.Contains(file.String(), "\033[") {
		t.Errorf("file output = %q, want no ANSI codes", file.String())
	}
}

func TestLoggerWithoutColor(t *testing.T) {
	var console, file bytes.Buffer
	newLogger(&console, &file, false).Printf("CRITICAL: boom")
	if strings.Contains(console.String(), "\033[") {
		t.Errorf("console output = %q, want no ANSI codes", console.String())
	}
}

func TestNew(t *testing.T) {
	if New(t.TempDir()+"/app.log") == nil {
		t.Fatal("New() = nil")
	}
}

func TestColorizeLineColors(t *testing.T) {
	tests := []struct {
		line, want string // want is the color code, or "" for none
	}{
		{"CRITICAL: database gone", ansiRed},
		{"Error checking snapshots for event 1: boom", ansiRed},
		{"Failed to send DM: closed", ansiRed},
		{"OSRS API fetch failed for Zezima", ansiRed},
		{"pb approval failed: boom", ansiRed},
		{"Firebase Remote Config: fetch success", ansiGreen},
		{"Database initialized successfully", ansiGreen},
		{"Logged in as Bot#1", ansiGreen},
		{"Rollover commit complete", ansiBold + ansiGreen},
		{"Creating initial snapshots for event 4 (botw) that just started", ansiGreen},
		{"Startup guild cleanup: complete", ansiGreen},
		{"Startup guild cleanup: 2 guilds", ansiHiBlue},
		{"WARNING: Found 2 active botw events", ansiYellow},
		{"Warning: failed to create snapshots", ansiYellow},
		{"Guild 1 became unavailable", ansiYellow},
		{"Scheduler started", ansiHiCyan},
		{"Taking initial snapshot update for active events...", ansiDim},
		{"Shutting down: deferring rollover", ansiMagenta},
		{"[Guild 1] 3 accounts failed: not on hiscores (3): a, b, c", ansiRed},
		{"[Guild 1] 2 accounts parked (not on hiscores for 2+ days, rechecked daily): a, b", ansiHiBlue},
		{"[Guild 1] BOTW selection", ansiCyan},
		{"BOTW selection", ansiCyan},
		{"  weights (total 1.0):", ansiDim},
		{"    [ 0] Vorkath  <- picked", ansiGreen},
		{"  roll: 0.3 in [0, 1)", ansiYellow},
		{"  pool:    3 candidates", ansiDim},
		{"[Guild 1] Rollover Log sent", ansiGreen},
		{"[Guild 1] Renamed category 1", ansiCyan},
		{"[Guild 1] Created channel botw", ansiGreen},
		{"[Guild 1] Setup already in progress", ansiDim},
		{"Bot removed from guild 1", ansiMagenta},
		{"Guild event received: create", ansiHiBlue},
		{"Discord bot is running", ansiHiCyan},
		{"Hourly updater stopped", ansiDim},
		{"just some text", ""},
	}
	for _, tt := range tests {
		got := colorizeLine(tt.line)
		want := tt.line
		if tt.want != "" {
			want = tt.want + tt.line + ansiReset
		}
		if got != want {
			t.Errorf("colorizeLine(%q) = %q, want %q", tt.line, got, want)
		}
	}
}
