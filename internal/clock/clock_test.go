package clock

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// at runs test at the given real time, with the bot's clock not jumped.
func at(t *testing.T, realTime string, test func(t *testing.T, j *Jumper)) {
	t.Helper()
	start, err := time.Parse(time.DateTime, realTime)
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(start))
		t.Cleanup(func() { ahead.Store(0) })
		test(t, NewJumper(filepath.Join(t.TempDir(), "dev-clock.txt")))
	})
}

func wantNow(t *testing.T, want string) {
	t.Helper()
	if got := Now().Format(time.DateTime); got != want {
		t.Errorf("Now() = %s, want %s", got, want)
	}
}

func jump(t *testing.T, j *Jumper, day time.Weekday) {
	t.Helper()
	got, err := j.JumpTo(day)
	if err != nil {
		t.Fatalf("JumpTo(%v): %v", day, err)
	}
	if !got.Equal(Now()) {
		t.Errorf("JumpTo(%v) = %v, but Now() = %v", day, got, Now())
	}
}

func TestJumpTo(t *testing.T) {
	tests := []struct {
		name, now string
		day       time.Weekday
		want      string
	}{
		{"wednesday to friday", "2026-12-30 13:14:15", time.Friday, "2027-01-01 00:00:00"},
		{"wednesday to sunday", "2026-12-30 13:14:15", time.Sunday, "2027-01-03 00:00:00"},
		{"start of friday to the friday after", "2027-01-01 00:00:00", time.Friday, "2027-01-08 00:00:00"},
		{"saturday to the friday after", "2027-01-02 23:59:59", time.Friday, "2027-01-08 00:00:00"},
		{"friday to sunday", "2027-01-01 00:00:30", time.Sunday, "2027-01-03 00:00:00"},
		{"sunday to the sunday after", "2027-01-03 08:00:00", time.Sunday, "2027-01-10 00:00:00"},
		{"sunday to friday", "2027-01-03 08:00:00", time.Friday, "2027-01-08 00:00:00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			at(t, tt.now, func(t *testing.T, j *Jumper) {
				jump(t, j, tt.day)
				wantNow(t, tt.want)
			})
		})
	}
}

func TestJumpsAddUpAndSurviveARestart(t *testing.T) {
	at(t, "2026-12-23 10:00:00", func(t *testing.T, j *Jumper) {
		jump(t, j, time.Friday)
		jump(t, j, time.Sunday)
		jump(t, j, time.Friday)
		wantNow(t, "2027-01-01 00:00:00")

		time.Sleep(90 * time.Minute)
		wantNow(t, "2027-01-01 01:30:00")

		ahead.Store(0) // the process stops; an hour passes before it is back
		time.Sleep(time.Hour)
		restarted := NewJumper(j.path)
		if err := restarted.Restore(); err != nil {
			t.Fatalf("Restore: %v", err)
		}
		wantNow(t, "2027-01-01 02:30:00")
		jump(t, restarted, time.Sunday)
		wantNow(t, "2027-01-03 00:00:00")

		if got, want := ToReal(Now().Add(time.Hour)), time.Now().Add(time.Hour); !got.Equal(want) {
			t.Errorf("ToReal(in an hour) = %v, want %v", got, want)
		}
		if got, want := FromReal(time.Now().Add(time.Hour)), Now().Add(time.Hour); !got.Equal(want) {
			t.Errorf("FromReal(in an hour) = %v, want %v", got, want)
		}
	})
}

func TestRealTimeUnlessRestored(t *testing.T) {
	at(t, "2026-12-30 12:00:00", func(t *testing.T, j *Jumper) {
		if err := j.Restore(); err != nil {
			t.Errorf("Restore() without a saved jump = %v, want nil", err)
		}
		jump(t, j, time.Sunday)
		ahead.Store(0) // a new process that does not call Restore: the clan bot
		NewJumper(j.path)
		wantNow(t, "2026-12-30 12:00:00")
	})
}

func TestUnusableSavedJump(t *testing.T) {
	for _, content := range []string{"", "tomorrow", "-24h"} {
		t.Run(content, func(t *testing.T) {
			at(t, "2026-12-30 12:00:00", func(t *testing.T, j *Jumper) {
				if err := os.WriteFile(j.path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := j.Restore(); err == nil || !strings.Contains(err.Error(), "saved jump") {
					t.Errorf("Restore() = %v, want an error about the saved jump", err)
				}
				wantNow(t, "2026-12-30 12:00:00")
				jump(t, j, time.Friday) // replaces the bad file
				if err := j.Restore(); err != nil {
					t.Errorf("Restore() after a new jump: %v", err)
				}
				wantNow(t, "2027-01-01 00:00:00")
			})
		})
	}
}

func TestJumpThatCannotBeSavedDoesNotHappen(t *testing.T) {
	at(t, "2026-12-30 12:00:00", func(t *testing.T, j *Jumper) {
		if _, err := NewJumper(filepath.Join(t.TempDir(), "missing", "dev-clock.txt")).JumpTo(time.Friday); err == nil {
			t.Error("JumpTo() with an unwritable file succeeded, want an error")
		}
		wantNow(t, "2026-12-30 12:00:00")
	})
}
