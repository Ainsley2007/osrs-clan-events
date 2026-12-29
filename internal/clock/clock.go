// Package clock tells what time it is for the bot. Every rule (when a week
// ends, when a poll opens, what is stored in the database) must ask Now, never
// time.Now; TestOnlyTheClockAsksForTheRealTime guards this. Measuring how long
// something takes, timeouts and rate limits use the real time.
//
// The bot's time is the real time, except in dev mode, where a Jumper can move
// it forward.
package clock

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ahead is how many nanoseconds the bot's time is ahead of the real time.
var ahead atomic.Int64

// Now returns the bot's time, in UTC.
func Now() time.Time {
	return FromReal(time.Now().UTC())
}

// FromReal converts a real time that another service reports, such as the end
// of a Discord poll, to the bot's time.
func FromReal(t time.Time) time.Time {
	return t.Add(Ahead())
}

// ToReal converts a time of the bot to the real time, for a service that counts
// down to it, such as Discord.
func ToReal(t time.Time) time.Time {
	return t.Add(-Ahead())
}

// Ahead returns how far the bot's time is ahead of the real time. It changes
// only when a Jumper moves the time.
func Ahead() time.Duration {
	return time.Duration(ahead.Load())
}

// Jumper moves the bot's time forward and remembers that in a file, so it
// survives a restart. Only dev mode may create one.
type Jumper struct {
	path string
	mu   sync.Mutex
}

// NewJumper returns a Jumper that saves its jumps at path. The bot's time does
// not change until Restore or JumpTo is called.
func NewJumper(path string) *Jumper {
	return &Jumper{path: path}
}

// Restore continues from the saved jumps. Without any, or if they cannot be
// read, the bot's time is the real time.
func (j *Jumper) Restore() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	ahead.Store(0)
	data, err := os.ReadFile(j.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read saved jump: %w", err)
	}
	saved, err := time.ParseDuration(strings.TrimSpace(string(data)))
	if err != nil {
		return fmt.Errorf("parse saved jump in %s: %w", j.path, err)
	}
	if saved < 0 {
		return fmt.Errorf("saved jump in %s goes back in time: %v", j.path, saved)
	}
	ahead.Store(int64(saved))
	return nil
}

// JumpTo moves the bot's time forward to the next 00:00 UTC on day, a week
// ahead if it already is that day, and returns the time it jumped to. If the
// jump cannot be saved, the time does not change.
func (j *Jumper) JumpTo(day time.Weekday) (time.Time, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := Now()
	days := (int(day)-int(now.Weekday())+6)%7 + 1
	target := time.Date(now.Year(), now.Month(), now.Day()+days, 0, 0, 0, 0, time.UTC)
	jumped := time.Duration(ahead.Load()) + target.Sub(now)
	if err := j.save(jumped); err != nil {
		return time.Time{}, fmt.Errorf("save jump: %w", err)
	}
	ahead.Store(int64(jumped))
	return target, nil
}

// save replaces the file in one step, so a crash cannot leave half of it.
func (j *Jumper) save(jumped time.Duration) error {
	tmp := j.path + ".tmp"
	if err := os.WriteFile(tmp, []byte(jumped.String()+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, j.path)
}
