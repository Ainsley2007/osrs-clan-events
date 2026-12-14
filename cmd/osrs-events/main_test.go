package main

import (
	"os"
	"strings"
	"testing"
)

// TestRunFailsFastOnMissingConfig checks that a misconfigured bot stops with
// a clear error before creating any files or contacting any service.
func TestRunFailsFastOnMissingConfig(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for _, k := range []string{"DISCORD_TOKEN", "GOOGLE_APPLICATION_CREDENTIALS", "DATABASE_PATH", "LOG_FILE",
		"R2_ACCOUNT_ID", "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY", "R2_BUCKET", "R2_PUBLIC_BASE_URL"} {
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
