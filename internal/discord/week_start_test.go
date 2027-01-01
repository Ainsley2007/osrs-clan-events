package discord

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/firebase"
	"osrs-events/internal/osrs"
)

// takeStarts returns the messages about started weeks since the last call.
func (b *devBot) takeStarts() []string {
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	log := b.discord.weekLog
	b.discord.weekLog = nil
	return log
}

// wantStartedLog wants one message about a new week and nothing else.
func (b *devBot) wantStartedLog(t *testing.T, rest string) {
	t.Helper()
	want := "✅ **The week started**\n🎯 " + b.event(t, database.EventTypeBOTW).MetricJSONID + "\n📚 " + b.event(t, database.EventTypeSOTW).MetricJSONID +
		"\nEnds <t:1798934400:R>. Picked at random" + rest
	if log, other := b.takeStarts(), b.discord.takeAdminLog(); len(log) != 1 || log[0] != want || len(other) != 0 {
		t.Errorf("admin log = %q and %q, want one message %q", log, other, want)
	}
}

func TestTheFirstWeekStartsByItself(t *testing.T) {
	for _, tt := range troubles {
		t.Run(tt.name, func(t *testing.T) {
			runManyAccounts(t, func(t *testing.T, b *devBot) {
				b.skipRanksLine(t)
				b.discord.takeAdminLog()
				time.Sleep(50 * time.Second) // just before the first try
				tt.begin(b)
				var notFound []string
				for rsn, err := range b.hiscores.errs {
					if _, ok := err.(*osrs.PlayerNotFoundError); ok {
						notFound = append(notFound, rsn)
					}
				}
				slices.Sort(notFound)
				if tt.slow {
					time.Sleep(15 * time.Minute)
				}
				time.Sleep(7 * time.Minute)
				synctest.Wait()
				b.wantRunning(t, tt.found)
				if tt.why == "" {
					rest := ""
					if len(notFound) > 0 {
						rest = "\n\n⚠️ Not on the hiscores, so without a start value yet: `" + strings.Join(notFound, "`, `") + "`"
					}
					b.wantStartedLog(t, rest)
					b.wantOneCallPerAccount(t)
					if weekly := b.discord.weeklyPost(t).content; !strings.Contains(weekly, "Ends <t:1798934400:R>") {
						t.Errorf("weekly post = %q, want the new week", weekly)
					}
					return
				}
				want := " ⚠️ **The week did not start:** " + tt.why + ". The bot tries again every 10 minutes"
				if len(notFound) > 0 {
					want += "\n\n**Not found on the hiscores:** `" + strings.Join(notFound, "`, `") + "`"
				}
				if len(notFound) == manyAccounts/2 {
					want += "\n\nIf a name is wrong, fix it with `/accounts`"
				}
				if log := b.discord.takeAdminLog(); len(log) != 1 || log[0] != want {
					t.Errorf("admin log = %q, want one message %q", log, want)
				}
				b.hiscores.errs, b.hiscores.delay = nil, 0
				b.hiscores.calls = nil
				time.Sleep(12 * time.Minute)
				synctest.Wait()
				b.wantRunning(t, manyAccounts)
				b.wantStartedLog(t, "")
			})
		})
	}
}

// A start that keeps failing gives one message and a try about every 10 minutes.
func TestAFailingStartIsTriedEveryTenMinutes(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.skipRanksLine(t)
		b.discord.takeAdminLog()
		b.hiscores.errs = map[string]error{"Zezima": &osrs.APIError{StatusCode: 503}}
		time.Sleep(3 * time.Hour)
		synctest.Wait()
		if n := len(b.hiscores.calls); n < 16 || n > 19 {
			t.Errorf("%d tries in 3 hours, want about 18", n)
		}
		const want = " ⚠️ **The week did not start:** the hiscores gave no usable answer for `Zezima` (hiscores HTTP 503). The bot tries again every 10 minutes"
		if log := b.discord.takeAdminLog(); len(log) != 1 || log[0] != want {
			t.Errorf("admin log = %q, want only %q", log, want)
		}
		b.restart(t)
		letSchedulerRun()
		if log := b.discord.takeAdminLog(); len(log) != 0 {
			t.Errorf("admin log after a restart = %q, want nothing new", log)
		}
		b.hiscores.errs = nil
		time.Sleep(11 * time.Minute)
		synctest.Wait()
		b.wantStartedLog(t, "")
		b.wantRunning(t, 1)
	})
}

type noPools struct{}

func (noPools) FetchOSRSConfig(context.Context) (*firebase.OSRSConfig, error) {
	return nil, errors.New("rpc error: code = Unavailable")
}

func TestWeekDoesNotStartWithoutFirebaseOrDisk(t *testing.T) {
	for _, tt := range []struct {
		name    string
		breakIt func(b *devBot)
		want    string
	}{
		{"Firebase", func(b *devBot) { b.eventService = competition.NewEventService(b.store, b.snapshotService, noPools{}) }, "Firebase gave no list of bosses and skills"},
		{"disk", func(b *devBot) {
			b.eventService = competition.NewEventService(cannotSaveWeek{b.store}, b.snapshotService, b.metrics)
		}, "something went wrong in the bot"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runDevBot(t, func(t *testing.T, b *devBot) {
				b.stop()
				b.build(t)
				tt.breakIt(b)
				b.run(t)
				letSchedulerRun()
				b.wantRunning(t, 0)
				want := "⚠️ **The week did not start:** " + tt.want + ". The bot tries again every 10 minutes"
				if log := strings.Join(b.discord.takeAdminLog(), "\n"); !strings.Contains(log, want) || strings.Contains(log, "rpc error") || strings.Contains(log, "disk full") {
					t.Errorf("admin log = %q, want %q without the technical error", log, want)
				}
			})
		})
	}
}

// cannotSaveWeek is a store on which a start fails when it saves.
type cannotSaveWeek struct{ *database.SQLiteStore }

func (cannotSaveWeek) CreateEventsWithSnapshots(context.Context, []*database.EventWithSnapshots) error {
	return errors.New("disk full")
}

// Nobody has an account, in the first week and in the one after it.
func TestWeeksWithoutAccounts(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.stop()
		b.exec(t, `DELETE FROM accounts`)
		b.start(t)
		b.skipRanksLine(t)
		b.discord.takeAdminLog()
		letSchedulerRun()
		first := b.event(t, database.EventTypeBOTW)
		b.wantStartedLog(t, "")
		if weekly := b.discord.weeklyPost(t); weekly.embeds[0].Description == "" || len(b.hiscores.calls) != 0 {
			t.Errorf("weekly post = %+v after %d lookups, want the cards without any", weekly, len(b.hiscores.calls))
		}
		var output bytes.Buffer
		log.SetOutput(&output)
		time.Sleep(12 * time.Minute)
		synctest.Wait()
		log.SetOutput(os.Stderr)
		if strings.Contains(output.String(), "snapshot") {
			t.Errorf("log = %q, want nothing about start values", output.String())
		}

		b.jump("owner", "sunday")
		letSchedulerRun()
		second := b.event(t, database.EventTypeBOTW)
		if second.ID == first.ID || second.WeekNumber != 2 {
			t.Errorf("week %d runs, want the second one", second.WeekNumber)
		}
		b.addAccount(t, "user", "Zezima")
		b.jump("owner", "sunday")
		letSchedulerRun()
		if snapshots, err := b.store.SnapshotsByEvent(t.Context(), b.event(t, database.EventTypeBOTW).ID); err != nil || len(snapshots) != 1 {
			t.Errorf("%d start values in the third week, %v, want 1", len(snapshots), err)
		}
	})
}

func TestShutdownDuringAStart(t *testing.T) {
	runManyAccounts(t, func(t *testing.T, b *devBot) {
		b.discord.takeAdminLog()
		time.Sleep(80 * time.Second)
		if n := len(b.hiscores.calls); n == 0 || n >= manyAccounts {
			t.Fatalf("%d accounts were looked up, want the shutdown halfway", n)
		}
		began := time.Now()
		b.stop()
		if took := time.Since(began); took > 2*time.Second {
			t.Errorf("the shutdown took %v", took)
		}
		b.wantRunning(t, 0)
		if log := strings.Join(append(b.takeStarts(), b.discord.takeAdminLog()...), "\n"); strings.Contains(log, "week") {
			t.Errorf("admin log = %q, want nothing about the shutdown", log)
		}
		b.start(t)
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		b.wantRunning(t, manyAccounts)
	})
}

// stopWhileSaving is a store that gets a shutdown at the moment a start saves.
type stopWhileSaving struct {
	*database.SQLiteStore
	stop func()
}

func (s stopWhileSaving) CreateEventsWithSnapshots(ctx context.Context, events []*database.EventWithSnapshots) error {
	go s.stop()
	time.Sleep(time.Second)
	return s.SQLiteStore.CreateEventsWithSnapshots(ctx, events)
}

func TestShutdownWhileAStartSaves(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.stop()
		b.build(t)
		b.eventService = competition.NewEventService(stopWhileSaving{b.store, func() { b.stop() }}, b.snapshotService, b.metrics)
		b.run(t)
		letSchedulerRun()
		b.wantRunning(t, 1)
		if log := b.takeStarts(); len(log) != 1 {
			t.Errorf("messages about the start = %q, want 1", log)
		}
	})
}

// A week change that breaks off can leave only one of the two running.
func TestStartWhenOnlyOneRuns(t *testing.T) {
	for _, missing := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
		t.Run(string(missing), func(t *testing.T) {
			runWithBoards(t, func(t *testing.T, b *devBot) {
				b.startWeek(t)
				other := database.EventTypeBOTW
				if missing == other {
					other = database.EventTypeSOTW
				}
				before := b.event(t, other)
				time.Sleep(26 * time.Hour)
				synctest.Wait()
				b.takeStarts()
				if err := b.store.DeactivateEvent(t.Context(), b.event(t, missing).ID); err != nil {
					t.Fatalf("DeactivateEvent: %v", err)
				}
				began := time.Now()
				letSchedulerRun()

				log := b.takeStarts()
				want := "✅ **The week started**\n" + eventEmoji(missing) + " " + b.event(t, missing).MetricJSONID + "\nEnds <t:1798934400:R>. Picked at random"
				if len(log) != 1 || log[0] != want {
					t.Errorf("admin log = %q, want only %q", log, want)
				}
				if got := b.event(t, missing); !got.EndTime.Equal(before.EndTime) || got.StartTime.Before(began) {
					t.Errorf("%s runs from %v to %v, want from now to %v", missing, got.StartTime, got.EndTime, before.EndTime)
				}
				if got := b.event(t, other); got.ID != before.ID {
					t.Errorf("%s was replaced", other)
				}
			})
		})
	}
}

func TestStartThatPassesTheEndOfTheWeek(t *testing.T) {
	runManyAccounts(t, func(t *testing.T, b *devBot) {
		b.stop()
		sunday := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
		time.Sleep(time.Until(sunday.Add(-70 * time.Second)))
		b.start(t)
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		b.wantRunning(t, manyAccounts)
		for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
			got := b.event(t, eventType)
			if got.StartTime.Before(sunday) || got.StartTime.After(sunday.Add(time.Minute)) || !got.EndTime.Equal(sunday.AddDate(0, 0, 7)) {
				t.Errorf("%s runs from %v to %v, want the week after Sunday 3 January", eventType, got.StartTime, got.EndTime)
			}
		}
	})
}

// The first week starts on Saturday at 23:00 and lasts an hour.
func TestAFirstWeekOfAnHour(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.stop()
		time.Sleep(time.Until(time.Date(2027, 1, 2, 23, 0, 0, 0, time.UTC)))
		b.start(t)
		letSchedulerRun()
		b.wantRunning(t, 1)
		if got := b.event(t, database.EventTypeBOTW).EndTime; !got.Equal(time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)) {
			t.Errorf("the first week ends at %v, want Sunday", got)
		}
		time.Sleep(time.Hour + time.Minute)
		synctest.Wait()
		for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
			if got := b.event(t, eventType); got.WeekNumber != 2 || !got.EndTime.Equal(time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC)) {
				t.Errorf("%s = week %d until %v, want week 2", eventType, got.WeekNumber, got.EndTime)
			}
		}
	})
}

// A week that is over but can't change yet runs on, so nothing starts twice.
func TestAWeekThatCannotChangeIsNotStartedAgain(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.startWeek(t)
		before := b.event(t, database.EventTypeBOTW).ID
		b.hiscores.errs = map[string]error{"Zezima": &osrs.APIError{StatusCode: 503}}
		b.takeStarts()
		b.jump("owner", "sunday")
		time.Sleep(25 * time.Minute)
		synctest.Wait()
		if got := b.event(t, database.EventTypeBOTW); got.ID != before {
			t.Errorf("event %d runs, want the old one, %d", got.ID, before)
		}
		if log := strings.Join(append(b.takeStarts(), b.discord.takeAdminLog()...), "\n"); strings.Contains(log, "The week") {
			t.Errorf("admin log = %q, want nothing about a start", log)
		}
		b.hiscores.errs = nil
		letSchedulerRun()
		b.wantWeek(t, 2, "2027-01-03 00:00:00", b.event(t, database.EventTypeBOTW).PickedBy)
	})
}

// While a slow start looks up accounts, the points and the ranks go on.
func TestASlowStartHoldsUpNothing(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.member(t, "cleo", 0)
		b.hiscores.delay = 2 * time.Minute
		letSchedulerRun()
		if n := len(b.hiscores.calls); n != 0 {
			t.Fatalf("%d accounts were looked up, want the start to be busy with the first", n)
		}
		b.pay(t, "user", 13_000)
		b.pay(t, "cleo", 13_000)
		letSchedulerRun()
		b.wantRankPosts(t, twoEmeralds)
		b.wantRunning(t, 0)
		time.Sleep(4 * time.Minute)
		synctest.Wait()
		b.wantRunning(t, 2)
	})
}

func TestNoStartInAServerThatTheBotLeft(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		if err := b.store.SaveGuild(t.Context(), &database.Guild{GuildID: "left"}); err != nil {
			t.Fatal(err)
		}
		letSchedulerRun()
		b.wantRunning(t, 1)
		if events, err := b.store.AllEventsByGuildAndType(t.Context(), "left", database.EventTypeBOTW); err != nil || len(events) != 0 {
			t.Errorf("%d events in a server that the bot left, %v", len(events), err)
		}
	})
}

func TestWeekStartsAgainAfterABrokenOffChange(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.stop()
		b.build(t)
		broken := &brokenCommit{SQLiteStore: b.store}
		b.eventService = competition.NewEventService(broken, b.snapshotService, b.metrics)
		b.run(t)
		b.startWeek(t)
		before := len(b.discord.messages(t, "logs"))
		broken.on = true
		b.jump("owner", "sunday")
		letSchedulerRun()
		letSchedulerRun()
		log := ""
		for _, message := range b.discord.messages(t, "logs")[before:] {
			log += message.embeds[0].Description + "\n"
		}
		wantContains(t, "admin log", log, "⚠️ The Boss of the Week ended, but the next one could not start: create event: disk full. The bot tries again by itself\n",
			fmt.Sprintf("✅ **The week started**\n🎯 %s\n", b.event(t, database.EventTypeBOTW).MetricJSONID))
		if strings.Contains(log, "runs again") || strings.Index(log, "⚠️") > strings.Index(log, "✅ **The week started**") {
			t.Errorf("admin log = %q, want the problem and then the start", log)
		}
		for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
			if got := b.event(t, eventType).EndTime.Format(time.DateOnly); got != "2027-01-10" {
				t.Errorf("%s ends on %s, want 2027-01-10", eventType, got)
			}
		}
	})
}

// brokenCommit is a store that fails once to save the event of a week change.
type brokenCommit struct {
	*database.SQLiteStore
	on bool
}

func (s *brokenCommit) CreateEvent(ctx context.Context, event *database.Event) error {
	if s.on {
		s.on = false
		return errors.New("disk full")
	}
	return s.SQLiteStore.CreateEvent(ctx, event)
}
