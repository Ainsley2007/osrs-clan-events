package discord

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGuildWorkDebouncer_CoalescesBurstWork(t *testing.T) {
	var (
		mu    sync.Mutex
		calls []string
	)

	debouncer := newGuildWorkDebouncer(50*time.Millisecond, func(guildID string) {
		mu.Lock()
		calls = append(calls, guildID)
		mu.Unlock()
	})

	debouncer.schedule("g1")
	debouncer.schedule("g1")
	debouncer.schedule("g1")

	time.Sleep(120 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("expected 1 debounced call, got %d (%v)", len(calls), calls)
	}
	if calls[0] != "g1" {
		t.Fatalf("unexpected guild id: %q", calls[0])
	}
}

func TestGuildWorkDebouncer_RefreshesAgainAfterQuietPeriod(t *testing.T) {
	var (
		mu    sync.Mutex
		calls int
	)

	debouncer := newGuildWorkDebouncer(30*time.Millisecond, func(string) {
		mu.Lock()
		calls++
		mu.Unlock()
	})

	debouncer.schedule("g1")
	time.Sleep(80 * time.Millisecond)

	debouncer.schedule("g1")
	time.Sleep(80 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if calls != 2 {
		t.Fatalf("expected 2 debounced calls after quiet periods, got %d", calls)
	}
}

func TestGuildWorkDebouncerStop_CancelsPendingWork(t *testing.T) {
	var calls atomic.Int32
	d := newGuildWorkDebouncer(time.Hour, func(string) { calls.Add(1) })
	d.schedule("g1")
	d.schedule("g2")

	d.stop() // must return without waiting for the hour-long timers
	d.schedule("g3")

	if got := calls.Load(); got != 0 {
		t.Errorf("work ran %d times after stop, want 0", got)
	}
	if got := len(d.pending); got != 0 {
		t.Errorf("len(pending) = %d after stop, want 0", got)
	}
}

func TestGuildWorkDebouncerStop_WaitsForRunningWork(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var finished atomic.Bool
	d := newGuildWorkDebouncer(time.Millisecond, func(string) {
		close(started)
		<-release
		finished.Store(true)
	})
	d.schedule("g1")
	<-started

	stopped := make(chan struct{})
	go func() {
		d.stop()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("stop returned while work was still running")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	<-stopped
	if !finished.Load() {
		t.Error("stop returned before the running work finished")
	}
}
