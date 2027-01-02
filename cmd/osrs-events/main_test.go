package main

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/config"
	"osrs-events/internal/proofstorage"
)

// TestRunFailsFastOnMissingConfig checks that a misconfigured bot stops with
// a clear error before creating any files or contacting any service.
func TestRunFailsFastOnMissingConfig(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for _, k := range []string{"DISCORD_TOKEN", "GOOGLE_APPLICATION_CREDENTIALS", "DATABASE_PATH", "LOG_FILE",
		"R2_ACCOUNT_ID", "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY", "R2_BUCKET", "R2_PUBLIC_BASE_URL", "DEV_MODE", "POINTS_START"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}

	err := run()
	if err == nil || !strings.Contains(err.Error(), "DISCORD_TOKEN") {
		t.Fatalf("run() = %v, want an error naming DISCORD_TOKEN", err)
	}

	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		t.Errorf("run() created %q before validating its config", e.Name())
	}
}

func TestProofStoreInDevModeIsNotR2(t *testing.T) {
	r2 := proofstorage.R2Config{AccountID: "a", AccessKeyID: "k", SecretAccessKey: "s", Bucket: "pb-challenge", PublicBaseURL: "https://proofs.example"}
	for _, dev := range []bool{false, true} {
		store, err := newProofStore(&config.Config{DevMode: dev, R2: r2})
		if err != nil {
			t.Fatalf("newProofStore(dev=%v): %v", dev, err)
		}
		if _, isR2 := store.(*proofstorage.R2Store); isR2 == dev {
			t.Errorf("newProofStore(dev=%v) = %T", dev, store)
		}
	}
}

func TestRestoreDevClockReportsAnUnreadableJump(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "dev-clock.txt"), []byte("???"), 0o644); err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)

	if restoreDevClock(dir) == nil {
		t.Fatal("restoreDevClock() = nil, want a clock that can jump")
	}
	if !strings.Contains(logged.String(), "WARNING: the saved /dev-jump cannot be used, so the bot starts with the real time") {
		t.Errorf("log = %q, want a warning about the saved jump", logged.String())
	}
	if d := time.Until(clock.Now()).Abs(); d > time.Minute {
		t.Errorf("the bot's time is %v off the real time", d)
	}
}

func TestPointsStartText(t *testing.T) {
	for want, start := range map[string]time.Time{
		"POINTS_START is not set: the boss and the skill pay no points":                      {},
		"The boss and the skill pay points from the week that starts on Sunday 7 March 2027": time.Date(2027, 3, 7, 0, 0, 0, 0, time.UTC),
	} {
		if got := pointsStartText(start); got != want {
			t.Errorf("pointsStartText(%v) = %q, want %q", start, got, want)
		}
	}
}
