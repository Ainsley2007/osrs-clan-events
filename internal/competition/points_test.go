package competition

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
)

const (
	boss  = database.EventTypeBOTW
	skill = database.EventTypeSOTW
)

func day(year int, month time.Month, d int) time.Time {
	return time.Date(year, month, d, 0, 0, 0, 0, time.UTC)
}

// pointsTest is a guild g1 with a real store, in a bubble where time passes instantly.
type pointsTest struct {
	*testing.T
	store  *database.SQLiteStore
	db     *sql.DB // for looking at the stored rows
	points *PointsService
}

func runPoints(t *testing.T, start time.Time, test func(p *pointsTest)) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "points.db")
		store, err := database.NewSQLiteStore(path)
		if err != nil {
			t.Fatalf("NewSQLiteStore: %v", err)
		}
		defer store.Close()
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		defer db.Close()
		if err := store.SaveGuild(t.Context(), &database.Guild{GuildID: "g1"}); err != nil {
			t.Fatalf("SaveGuild: %v", err)
		}
		test(&pointsTest{t, store, db, NewPointsService(store, start)})
	})
}

func (p *pointsTest) goTo(when time.Time) {
	p.Helper()
	if d := time.Until(when); d > 0 {
		time.Sleep(d)
	}
}

// begin creates an event with a minimum of 100. gains holds the gain of every
// account of a member.
func (p *pointsTest) begin(eventType database.EventType, start time.Time, gains map[string][]int64) *database.Event {
	p.Helper()
	ctx := p.Context()
	event := &database.Event{GuildID: "g1", Type: eventType, MetricJSONID: "Vorkath", StartTime: start, EndTime: nextWeekStart(start),
		IsActive: true, ThresholdKC: 100, XPThreshold: 100, PointsPerKC: 7, PointsPerXP: 7}
	if err := p.store.CreateEvent(ctx, event); err != nil {
		p.Fatalf("CreateEvent: %v", err)
	}
	for user, accounts := range gains {
		if err := p.store.EnsureParticipant(ctx, user, "g1"); err != nil {
			p.Fatalf("EnsureParticipant: %v", err)
		}
		for i, gain := range accounts {
			account := &database.Account{RSN: fmt.Sprintf("%s %d", user, i), DiscordUserID: user, IsActive: true}
			if err := p.store.SaveAccount(ctx, account); err != nil {
				p.Fatalf("SaveAccount: %v", err)
			}
			if err := p.store.CreateSnapshot(ctx, &database.Snapshot{EventID: event.ID, AccountID: account.ID, StartValue: 1000, CurrentValue: 1000 + gain}); err != nil {
				p.Fatalf("CreateSnapshot: %v", err)
			}
		}
	}
	return event
}

func (p *pointsTest) end(event *database.Event) WeekPayout {
	p.Helper()
	payout, err := p.points.PayWeek(p.Context(), event)
	if err != nil {
		p.Fatalf("PayWeek: %v", err)
	}
	if err := p.store.DeactivateEvent(p.Context(), event.ID); err != nil {
		p.Fatalf("DeactivateEvent: %v", err)
	}
	return payout
}

func (p *pointsTest) play(eventType database.EventType, start time.Time, gains map[string][]int64) {
	p.Helper()
	p.end(p.begin(eventType, start, gains))
}

func (p *pointsTest) settle(want ...string) {
	p.Helper()
	got, err := p.points.SettleQuarters(p.Context())
	if err != nil {
		p.Fatalf("SettleQuarters: %v", err)
	}
	if !slices.Equal(got, want) {
		p.Errorf("SettleQuarters() = %v, want %v", got, want)
	}
}

func (p *pointsTest) correct(user string, amount int) {
	p.Helper()
	if _, err := p.points.AddCorrection(p.Context(), "g1", user, "admin", amount); err != nil {
		p.Fatalf("AddCorrection: %v", err)
	}
}

// rows returns the stored payouts that match where, one text per row.
func (p *pointsTest) rows(where string) []string {
	p.Helper()
	rows, err := p.db.Query(`SELECT discord_user_id || ' ' || source || ' ' || amount || ' ' || quarter || ' ' || COALESCE(once_key, '-') || ' | ' || reason
		FROM point_payouts WHERE ` + where + ` ORDER BY discord_user_id, source`)
	if err != nil {
		p.Fatalf("query: %v", err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var row string
		if err := rows.Scan(&row); err != nil {
			p.Fatalf("scan: %v", err)
		}
		got = append(got, row)
	}
	return got
}

func (p *pointsTest) wantRows(where string, want ...string) {
	p.Helper()
	if diff := cmp.Diff(want, p.rows(where)); diff != "" {
		p.Errorf("payouts where %s (-want +got):\n%s", where, diff)
	}
}

func (p *pointsTest) wantTotals(want map[string]int) {
	p.Helper()
	for user, points := range want {
		if got, err := p.store.TotalPoints(p.Context(), "g1", user); err != nil || got != points {
			p.Errorf("total of %s = %d, %v, want %d", user, got, err, points)
		}
	}
}

func TestWeekPayoutsFollowTheTable(t *testing.T) {
	week := day(2027, 2, 7)
	gains := map[string][]int64{
		"a": {500}, "b": {400}, "c": {300}, "d": {100},
		"e": {60, 60}, // reaches the minimum only together
		"f": {99},     // just under
		"g": {0},
		"h": {-900, 110}, // a loss counts as 0
	}
	runPoints(t, week, func(p *pointsTest) {
		p.goTo(week.AddDate(0, 0, 7))
		p.play(boss, week, gains)
		p.wantRows("1",
			"a botw_minimum 5000 2027-Q1 2027-02-07 | Vorkath: reached the minimum",
			"a botw_top3 3000 2027-Q1 2027-02-07 | Vorkath: place 1",
			"b botw_minimum 5000 2027-Q1 2027-02-07 | Vorkath: reached the minimum",
			"b botw_top3 2000 2027-Q1 2027-02-07 | Vorkath: place 2",
			"c botw_minimum 5000 2027-Q1 2027-02-07 | Vorkath: reached the minimum",
			"c botw_top3 1000 2027-Q1 2027-02-07 | Vorkath: place 3",
			"d botw_minimum 5000 2027-Q1 2027-02-07 | Vorkath: reached the minimum",
			"e botw_minimum 5000 2027-Q1 2027-02-07 | Vorkath: reached the minimum",
			"h botw_minimum 5000 2027-Q1 2027-02-07 | Vorkath: reached the minimum",
		)
		var paidAt time.Time
		if err := p.db.QueryRow(`SELECT paid_at FROM point_payouts LIMIT 1`).Scan(&paidAt); err != nil || !paidAt.Equal(time.Now()) {
			p.Errorf("paid_at = %v, %v, want %v", paidAt, err, time.Now())
		}

		p.play(skill, week, map[string][]int64{"a": {200}, "b": {300}, "c": {150}, "d": {100}, "f": {99}})
		p.wantTotals(map[string]int{"a": 8000 + 3000, "b": 7000 + 3500, "c": 6000 + 2500, "d": 5000 + 2000, "e": 5000, "f": 0, "g": 0, "h": 5000})
	})
}

func TestPayWeekTellsWhoGotPoints(t *testing.T) {
	week := day(2027, 2, 7)
	pay := func(start time.Time, gains map[string][]int64, want ...string) {
		t.Helper()
		runPoints(t, start, func(p *pointsTest) {
			event := p.begin(boss, week, gains)
			for _, want := range want {
				if got := p.end(event).String(); got != want {
					p.Errorf("PayWeek() = %q, want %q", got, want)
				}
			}
		})
	}
	const paid = "no points, because the points of this week were already paid"
	pay(week, map[string][]int64{"a": {100, 0}, "b": {60, 60}, "c": {99}}, "2 members got points", paid)
	pay(week, map[string][]int64{"a": {100}}, "1 member got points", paid)
	pay(week, map[string][]int64{"a": {99}}, "no points, because nobody reached the minimum")
	pay(week.AddDate(0, 0, 7), map[string][]int64{"a": {100}}, "no points, because the first week that pays starts on Sunday 14 February 2027")
	pay(time.Time{}, map[string][]int64{"a": {100}}, "no points, because points have not started yet")
}

func TestTopThreeNeedsTheMinimum(t *testing.T) {
	week := day(2027, 2, 7)
	runPoints(t, week, func(p *pointsTest) {
		p.play(boss, week, map[string][]int64{"a": {100}, "b": {99}, "c": {98}})
		p.play(skill, week, map[string][]int64{"a": {99}, "b": {50}})
		p.wantTotals(map[string]int{"a": 8000, "b": 0, "c": 0})
	})
}

func TestAMinimumOfZeroNeedsAGain(t *testing.T) {
	week := day(2027, 2, 7)
	runPoints(t, week, func(p *pointsTest) {
		event := p.begin(boss, week, map[string][]int64{"a": {1}, "b": {0}, "c": {-5}})
		event.ThresholdKC = 0
		if got := p.end(event); got.Members != 1 {
			p.Errorf("PayWeek() = %+v, want 1 paid member", got)
		}
		p.wantTotals(map[string]int{"a": 8000, "b": 0, "c": 0})
	})
}

func TestTiesShareThePlace(t *testing.T) {
	week := day(2027, 2, 7)
	runPoints(t, week, func(p *pointsTest) {
		p.play(boss, week, map[string][]int64{"a": {300}, "b": {200, 100}, "c": {150}, "d": {140}})
		p.wantTotals(map[string]int{"a": 8000, "b": 8000, "c": 6000, "d": 5000}) // 1, 1, 3, 4
		p.play(skill, week, map[string][]int64{"a": {400}, "b": {300}, "c": {200}, "d": {200}, "e": {150}})
		p.wantTotals(map[string]int{"c": 6000 + 2500, "d": 5000 + 2500, "e": 2000}) // 3, 3, 5
	})
}

func TestAWeekPaysOnce(t *testing.T) {
	week := day(2027, 2, 7)
	runPoints(t, week, func(p *pointsTest) {
		event := p.begin(boss, week, map[string][]int64{"a": {300}})
		p.end(event)
		p.end(event) // the bot stopped before it could close the event
		p.wantTotals(map[string]int{"a": 8000})

		// A second Boss event in the same week, started on Wednesday.
		p.play(boss, week.AddDate(0, 0, 3), map[string][]int64{"a": {300}, "b": {500}})
		p.wantTotals(map[string]int{"a": 8000, "b": 0})
		p.play(skill, week.AddDate(0, 0, 3), map[string][]int64{"b": {500}})
		p.wantTotals(map[string]int{"b": 3500})
		p.play(boss, week.AddDate(0, 0, 7), map[string][]int64{"b": {500}})
		p.wantTotals(map[string]int{"b": 3500 + 8000})

		_, err := p.db.Exec(`INSERT INTO point_payouts SELECT 999, guild_id, discord_user_id, source, 1, quarter, once_key, reason, paid_at
			FROM point_payouts WHERE discord_user_id = 'a' AND source = 'botw_minimum'`)
		if err == nil {
			p.Error("the database accepts a second payout for the same member, source and week")
		}
	})
}

func TestACrashDuringAPayoutLeavesNothingHalf(t *testing.T) {
	week := day(2027, 1, 3)
	runPoints(t, week, func(p *pointsTest) {
		failFor := func(user string) {
			p.Helper()
			if _, err := p.db.Exec(`DROP TRIGGER IF EXISTS crash; CREATE TRIGGER crash BEFORE INSERT ON point_payouts
				WHEN NEW.discord_user_id = '` + user + `' BEGIN SELECT RAISE(ABORT, 'crash'); END`); err != nil {
				p.Fatal(err)
			}
		}
		gains := map[string][]int64{"a": {300}, "b": {200}, "c": {100}}
		event := p.begin(boss, week, gains)
		failFor("c")
		if _, err := p.points.PayWeek(p.Context(), event); err == nil {
			p.Fatal("PayWeek succeeded, want the crash")
		}
		p.wantRows("1")
		failFor("nobody")
		p.end(event)
		for i := 1; i < 4; i++ {
			p.play(boss, week.AddDate(0, 0, 7*i), gains)
		}

		p.goTo(day(2027, 4, 4))
		failFor("b")
		if _, err := p.points.SettleQuarters(p.Context()); err == nil {
			p.Fatal("SettleQuarters succeeded, want the crash")
		}
		p.wantRows("source = 'quarter_top3'")
		failFor("nobody")
		p.settle("g1")
		p.wantTotals(map[string]int{"a": 4*8000 + 30000, "b": 4*7000 + 20000, "c": 4*6000 + 10000})
	})
}

func TestQuarterStarts(t *testing.T) {
	for q, want := range map[Quarter]string{
		{2027, 1}: "2027-01-03", {2027, 2}: "2027-04-04", {2027, 3}: "2027-07-04", {2027, 4}: "2027-10-03", {2028, 1}: "2028-01-02",
	} {
		if got := q.Start().Format(time.DateOnly); got != want {
			t.Errorf("%s starts on %s, want %s", q, got, want)
		}
	}

	lengths := map[int]bool{}
	for year := 2026; year < 2060; year++ {
		for n := 1; n <= 4; n++ {
			q := Quarter{year, n}
			weeks := int(q.End().Sub(q.Start()).Hours() / 24 / 7)
			lengths[weeks] = true
			for i := range weeks {
				week := q.Start().AddDate(0, 0, 7*i)
				if week.Weekday() != time.Sunday || QuarterOf(week) != q || QuarterOf(week.AddDate(0, 0, 7).Add(-time.Second)) != q {
					t.Fatalf("week %s is in %s to %s, want %s", week, QuarterOf(week), QuarterOf(week.AddDate(0, 0, 7).Add(-time.Second)), q)
				}
			}
			if next := QuarterOf(q.End()); next == q || next.Start() != q.End() {
				t.Errorf("after %s comes %s", q, next)
			}
			if parsed, err := parseQuarter(q.String()); err != nil || parsed != q {
				t.Errorf("parseQuarter(%q) = %v, %v", q, parsed, err)
			}
		}
	}
	if want := (map[int]bool{12: true, 13: true, 14: true}); !cmp.Equal(lengths, want) {
		t.Errorf("quarter lengths = %v, want %v", lengths, want)
	}
	for _, bad := range []string{"", "2027", "2027-Q0", "2027-Q5", "2027-Q1x"} {
		if _, err := parseQuarter(bad); err == nil {
			t.Errorf("parseQuarter(%q) succeeded", bad)
		}
	}
}

// quarterWeeks plays both competitions in weeks weeks from start.
func (p *pointsTest) quarterWeeks(start time.Time, weeks int, gains map[string][]int64) {
	p.Helper()
	for i := range weeks {
		week := start.AddDate(0, 0, 7*i)
		p.goTo(week.AddDate(0, 0, 7))
		p.play(boss, week, gains)
		p.play(skill, week, gains)
	}
}

func TestThirteenWeeksOfJoining(t *testing.T) {
	start := day(2027, 1, 3)
	runPoints(t, start, func(p *pointsTest) {
		p.quarterWeeks(start, 13, map[string][]int64{"a": {500}, "b": {400}, "c": {300}, "joins": {100}})
		p.wantTotals(map[string]int{"joins": 91000})
		p.wantRows("quarter != '2027-Q1'") // the week of 28 March was paid on 4 April
	})
}

func TestSevenWeeksOfWinning(t *testing.T) {
	start := day(2027, 1, 3)
	runPoints(t, start, func(p *pointsTest) {
		p.quarterWeeks(start, 7, map[string][]int64{"wins": {500}, "b": {400}})
		p.wantTotals(map[string]int{"wins": 80500})
	})
}

func TestQuarterBonus(t *testing.T) {
	start := day(2027, 1, 3)
	runPoints(t, start, func(p *pointsTest) {
		// first joins both in 3 weeks, so 6 payouts but only 3 joined weeks.
		p.quarterWeeks(start, 3, map[string][]int64{"first": {900}, "b": {300}, "c": {200}, "d": {200}, "e": {100}, "left": {800}})
		p.play(skill, day(2027, 3, 21), map[string][]int64{"b": {300}, "c": {200}, "d": {200}, "e": {100}, "left": {800}})
		if err := p.store.DeleteParticipant(p.Context(), "left", "g1"); err != nil {
			p.Fatal(err)
		}
		p.correct("first", 500000)
		p.correct("b", -1000000) // four joined weeks, but the lowest score
		p.goTo(day(2027, 4, 3))
		p.settle() // still running

		lastBoss := p.begin(boss, day(2027, 3, 28), nil)
		lastSkill := p.begin(skill, day(2027, 3, 28), map[string][]int64{"e": {100}})
		p.goTo(day(2027, 4, 4))
		p.end(lastBoss)
		p.settle() // waits for the Skill event
		p.wantRows("source = 'quarter_top3'")
		p.goTo(day(2027, 4, 4).Add(7 * time.Minute))
		p.end(lastSkill)
		p.begin(boss, day(2027, 4, 4), nil) // the new week does not hold it up
		p.settle("g1")
		p.settle()

		// c and d share the second place, so b is fourth.
		p.wantRows("source = 'quarter_top3'",
			"c quarter_top3 20000 2027-Q1 2027-Q1 | Quarter 1: place 2",
			"d quarter_top3 20000 2027-Q1 2027-Q1 | Quarter 1: place 2",
			"e quarter_top3 30000 2027-Q1 2027-Q1 | Quarter 1: place 1",
		)
		standings, err := p.points.QuarterStandings(p.Context(), "g1", Quarter{2027, 2})
		if err != nil || len(standings) != 0 {
			p.Errorf("QuarterStandings() = %v, %v, want an empty second quarter", standings, err)
		}
		winners, err := p.points.QuarterWinners(p.Context(), "g1", Quarter{2027, 1})
		if want := []QuarterStanding{{"e", 30000, 1}, {"c", 20000, 2}, {"d", 20000, 2}}; err != nil || !cmp.Equal(winners, want) {
			p.Errorf("QuarterWinners() = %v, %v, want %v", winners, err, want)
		}
		p.wantTotals(map[string]int{"e": 3*7000 + 2000 + 3500 + 30000})
	})
}

func TestQuarterBonusTieForThirdPlace(t *testing.T) {
	start := day(2027, 1, 3)
	runPoints(t, start, func(p *pointsTest) {
		p.quarterWeeks(start, 4, map[string][]int64{"a": {500}, "b": {400}, "c": {300}, "d": {300}, "e": {100}})
		p.goTo(day(2027, 4, 4))
		p.settle("g1")
		p.wantRows("source = 'quarter_top3'",
			"a quarter_top3 30000 2027-Q1 2027-Q1 | Quarter 1: place 1",
			"b quarter_top3 20000 2027-Q1 2027-Q1 | Quarter 1: place 2",
			"c quarter_top3 10000 2027-Q1 2027-Q1 | Quarter 1: place 3",
			"d quarter_top3 10000 2027-Q1 2027-Q1 | Quarter 1: place 3",
		)
	})
}

func TestQuarterWithoutQualifyingMembersPaysNothing(t *testing.T) {
	start := day(2027, 1, 3)
	runPoints(t, start, func(p *pointsTest) {
		p.quarterWeeks(start, 3, map[string][]int64{"a": {500}})
		p.goTo(day(2027, 4, 4))
		p.settle("g1")
		p.settle()
		p.wantRows("source = 'quarter_top3'")
	})
}

func TestBonusAfterBeingOffline(t *testing.T) {
	start := day(2027, 1, 3)
	runPoints(t, start, func(p *pointsTest) {
		p.quarterWeeks(start, 12, map[string][]int64{"a": {500}})
		last := p.begin(boss, day(2027, 3, 28), map[string][]int64{"a": {500}})
		p.goTo(day(2027, 7, 20)) // two quarters later
		p.end(last)
		p.settle("g1")
		p.wantRows("quarter != '2027-Q1'")
		p.wantTotals(map[string]int{"a": 12*11500 + 8000 + 30000})
	})
}

func TestPointsStart(t *testing.T) {
	gains := map[string][]int64{"a": {500}}
	start := day(2027, 2, 7)
	runPoints(t, start, func(p *pointsTest) {
		p.quarterWeeks(day(2027, 1, 10), 3, gains)
		running := p.begin(boss, day(2027, 2, 3), gains) // its week started on 31 January
		p.goTo(start)
		p.end(running)
		p.wantRows("1")
		p.quarterWeeks(start, 3, gains)
		p.wantTotals(map[string]int{"a": 3 * 11500})
		p.goTo(day(2027, 4, 4))
		p.settle("g1")
		p.wantRows("source = 'quarter_top3'") // three joined weeks: those before the start do not count
	})
	runPoints(t, time.Time{}, func(p *pointsTest) {
		p.quarterWeeks(day(2027, 1, 3), 5, gains)
		p.goTo(day(2027, 4, 4))
		p.settle()
		p.wantRows("1")
	})
}

func TestAddCorrection(t *testing.T) {
	runPoints(t, day(2027, 1, 3), func(p *pointsTest) {
		if err := p.store.SaveParticipant(p.Context(), &database.Participant{DiscordUserID: "a", GuildID: "g1", TotalPointsBOTW: 777, TotalPointsSOTW: 88}); err != nil {
			p.Fatal(err)
		}
		p.goTo(day(2027, 4, 5))
		p.correct("a", 500)
		p.correct("a", 500)
		p.correct("a", -200)
		p.wantRows("amount < 0", "a correction -200 2027-Q2 - | correction by admin admin")
		p.wantTotals(map[string]int{"a": 800})
		if standings, err := p.points.QuarterStandings(p.Context(), "g1", Quarter{2027, 2}); err != nil || !cmp.Equal(standings, []QuarterStanding{{"a", 800, 1}}) {
			p.Errorf("QuarterStandings() = %v, %v, want a with 800", standings, err)
		}
		if _, err := p.points.AddCorrection(p.Context(), "g1", "nobody", "admin", 1); !errors.Is(err, ErrParticipantNotFound) {
			p.Errorf("AddCorrection(nobody) = %v, want ErrParticipantNotFound", err)
		}
		if old, err := p.store.Participant(p.Context(), "a", "g1"); err != nil || old.TotalPointsBOTW != 777 || old.TotalPointsSOTW != 88 {
			p.Errorf("old totals = %+v, %v, want them unchanged", old, err)
		}
	})
}

func TestDeletingAGuildDeletesItsPoints(t *testing.T) {
	start := day(2027, 1, 3)
	runPoints(t, start, func(p *pointsTest) {
		p.quarterWeeks(start, 1, map[string][]int64{"a": {500}})
		p.goTo(day(2027, 4, 4))
		p.settle("g1")
		if err := p.store.DeleteGuild(context.Background(), "g1"); err != nil {
			p.Fatal(err)
		}
		var left int
		if err := p.db.QueryRow(`SELECT (SELECT COUNT(*) FROM point_payouts) + (SELECT COUNT(*) FROM settled_quarters)`).Scan(&left); err != nil || left != 0 {
			p.Errorf("%d rows left, %v, want none", left, err)
		}
	})
}
