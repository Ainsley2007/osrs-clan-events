package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
)

// fakeStarts starts a week in every guild, except in those that fail.
type fakeStarts struct {
	*mockCompletionEvents
	fail  map[string]bool
	tries map[string]int
	runs  map[string]bool
}

func (f *fakeStarts) StartWeek(_ context.Context, guildID string, _ sync.Locker) (*competition.StartedWeek, error) {
	if f.runs[guildID] {
		return nil, &competition.WeekRunningError{}
	}
	f.tries[guildID]++
	if f.fail[guildID] {
		return nil, errors.New("hiscores down")
	}
	f.runs[guildID] = true
	return &competition.StartedWeek{Events: []*database.Event{{GuildID: guildID}}}, nil
}

type guildListStore struct {
	*mockCompletionStore
	guildIDs []string
}

func (s guildListStore) ListGuildIDs(context.Context) ([]string, error) { return s.guildIDs, nil }

// Two servers and one that the bot was removed from. The hiscores fail for the
// accounts of the first one.
func TestStartsInSeveralServers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		events := &fakeStarts{&mockCompletionEvents{}, map[string]bool{"g1": true}, map[string]int{}, map[string]bool{}}
		discord := &recordingDiscord{notIn: map[string]bool{"left": true}, publishErr: errors.New("Discord is down")}
		store, snapshots := guildListStore{&mockCompletionStore{}, []string{"g1", "g2", "left"}}, &mockCompletionSnapshots{}
		s := New(store, events, snapshots, snapshots, noopVotes{}, discord, discord, noopRanks{}, discord, discord)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { s.runStarts(ctx); close(done) }()
		minute := func() {
			s.startWeeksSoon()
			time.Sleep(time.Minute)
			synctest.Wait()
		}
		for range 30 {
			minute()
		}
		if events.tries["g1"] != 3 || events.tries["g2"] != 1 || events.tries["left"] != 0 {
			t.Errorf("tries in 30 minutes = %v, want 3 for g1, 1 for g2 and none for the server that the bot left", events.tries)
		}
		if !slices.Equal(discord.started, []string{"g2"}) || !strings.HasPrefix(discord.notStarted[0], "g1: ") {
			t.Errorf("started %q, not started %q", discord.started, discord.notStarted)
		}
		if got := s.takeUnpublished(); !slices.Equal(got, []string{"g2"}) {
			t.Errorf("to publish again = %q, want g2, because Discord was down", got)
		}
		cancel()
		<-done
	})
}
