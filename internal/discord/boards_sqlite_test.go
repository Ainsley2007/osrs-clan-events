package discord

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
)

func newBoardStore(t *testing.T) *database.SQLiteStore {
	t.Helper()
	store, err := database.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.SaveGuild(t.Context(), &database.Guild{GuildID: "g1"}); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}
	return store
}

// addMember adds a participant with one account per gain and snapshots
// each account in eventID with that gain.
func addMember(t *testing.T, store *database.SQLiteStore, userID string, eventID int64, gains map[string]int64) {
	t.Helper()
	ctx := t.Context()
	if err := store.EnsureParticipant(ctx, userID, "g1"); err != nil {
		t.Fatalf("EnsureParticipant: %v", err)
	}
	for rsn, gain := range gains {
		acc := &database.Account{RSN: rsn, DiscordUserID: userID, IsActive: true}
		if err := store.SaveAccount(ctx, acc); err != nil {
			t.Fatalf("SaveAccount: %v", err)
		}
		if err := store.CreateSnapshot(ctx, &database.Snapshot{EventID: eventID, AccountID: acc.ID, StartValue: 1000, CurrentValue: 1000 + gain}); err != nil {
			t.Fatalf("CreateSnapshot: %v", err)
		}
	}
}

// gains gives each member u0, u1, ... one account with a gain.
func gains(t *testing.T, store *database.SQLiteStore, event *database.Event, values ...int64) {
	t.Helper()
	for i, gain := range values {
		addMember(t, store, fmt.Sprintf("u%d", i), event.ID, map[string]int64{fmt.Sprintf("%s %d", event.Type, i): gain})
	}
}

func newTestBoard(store *database.SQLiteStore, pointsStart time.Time) *eventBoard {
	return newEventBoard(store, competition.NewPointsService(store, pointsStart), api{}, nil)
}

// addEvent adds the Boss or the Skill of the week that starts at start, and ends
// the running one.
func addEvent(t *testing.T, store *database.SQLiteStore, eventType database.EventType, metric string, start time.Time) *database.Event {
	t.Helper()
	if running, err := store.ActiveEvent(t.Context(), "g1", eventType); err == nil {
		if err := store.DeactivateEvent(t.Context(), running.ID); err != nil {
			t.Fatalf("DeactivateEvent: %v", err)
		}
	}
	event := &database.Event{
		GuildID: "g1", Type: eventType, WeekNumber: 88, MetricJSONID: metric, StartTime: start, EndTime: start.AddDate(0, 0, 7),
		IsActive: true, ThresholdKC: 10, XPThreshold: 50000,
	}
	if err := store.CreateEvent(t.Context(), event); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	return event
}

func wantText(t *testing.T, what, got string, want ...string) {
	t.Helper()
	if diff := cmp.Diff(strings.Join(want, "\n"), got); diff != "" {
		t.Errorf("%s (-want +got):\n%s", what, diff)
	}
}

func eventCard(t *testing.T, store *database.SQLiteStore, pointsStart time.Time, event *database.Event) *discordgo.MessageEmbed {
	t.Helper()
	card, err := newTestBoard(store, pointsStart).eventCard(t.Context(), event)
	if err != nil {
		t.Fatalf("eventCard: %v", err)
	}
	return card
}

var (
	pointsStart = time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
	weekSeven   = time.Date(2027, 2, 14, 0, 0, 0, 0, time.UTC) // of 13 in Quarter 1
)

func TestBossCard(t *testing.T) {
	store := newBoardStore(t)
	event := addEvent(t, store, database.EventTypeBOTW, "Zulrah", weekSeven)
	addMember(t, store, "multi", event.ID, map[string]int64{"Main": 44, "Alt": 20, "Shrunk": -40}) // a drop counts as 0
	addMember(t, store, "tie-b", event.ID, map[string]int64{"Bee": 15})
	addMember(t, store, "tie-a", event.ID, map[string]int64{"Ay": 15})
	addMember(t, store, "fourth", event.ID, map[string]int64{"Four": 10})
	for i, gain := range []int64{7, 1, 1, 1, 1, 1} {
		addMember(t, store, fmt.Sprintf("low%d", i), event.ID, map[string]int64{fmt.Sprintf("Low %d", i): gain})
	}
	addMember(t, store, "down", event.ID, map[string]int64{"Down": -5})

	card := eventCard(t, store, pointsStart, event)
	if card.Title != "🎯 Boss of the Week: Zulrah" {
		t.Errorf("title = %q", card.Title)
	}
	if want := "https://oldschool.runescape.wiki/images/thumb/Zulrah_%28serpentine%29.png/280px-Zulrah_%28serpentine%29.png"; card.Thumbnail == nil || card.Thumbnail.URL != want {
		t.Errorf("picture = %+v, want %s", card.Thumbnail, want)
	}
	wantText(t, "Boss card", card.Description,
		"**Goal: 10 kills** for 5,000 points", "Top 3 extra: 3,000 / 2,000 / 1,000", "",
		"🥇 **<@multi>** · 64 kills · +8,000 points",
		"🥈 **<@tie-a>** · 15 kills · +7,000 points",
		"🥈 **<@tie-b>** · 15 kills · +7,000 points",
		"4️⃣ **<@fourth>** · 10 kills · +5,000 points", "",
		"**On the way**",
		"<@low0> 7 kills · <@low1> 1 kill · 4 more")
	if card.Footer != nil {
		t.Errorf("footer = %+v, want none, because nobody knows who picked it", card.Footer)
	}
}

func TestSkillCard(t *testing.T) {
	store := newBoardStore(t)
	event := addEvent(t, store, database.EventTypeSOTW, "Slayer", weekSeven)
	event.PickedBy = database.PickedByAdmin

	const goal, extra = "**Goal: 50,000 XP** for 2,000 points", "Top 3 extra: 1,500 / 1,000 / 500"
	empty := eventCard(t, store, pointsStart, event)
	wantText(t, "empty card", empty.Description, goal, extra, "", "Nobody reached the goal yet")
	if empty.Footer == nil || empty.Footer.Text != "Picked by an admin" {
		t.Errorf("footer = %+v, want who picked it", empty.Footer)
	}

	gains(t, store, event, 90000, 400)
	card := eventCard(t, store, pointsStart, event)
	if card.Title != "📚 Skill of the Week: Slayer" || card.Thumbnail == nil {
		t.Errorf("card = %+v, want the title and picture of Slayer", card)
	}
	wantText(t, "Skill card", card.Description, goal, extra, "", "🥇 **<@u0>** · 90,000 XP · +3,500 points", "", "**On the way**", "<@u1> 400 XP")
	wantText(t, "warm-up card", eventCard(t, store, time.Time{}, event).Description,
		"**Goal: 50,000 XP**", "", "🥇 **<@u0>** · 90,000 XP", "", "**On the way**", "<@u1> 400 XP")

	if _, err := competition.NewPointsService(store, pointsStart).PayWeek(t.Context(), event); err != nil {
		t.Fatalf("PayWeek: %v", err)
	}
	wantText(t, "card of a paid week", eventCard(t, store, pointsStart, event).Description,
		"**Goal: 50,000 XP**", "The points of this week are paid already", "", "🥇 **<@u0>** · 90,000 XP", "", "**On the way**", "<@u1> 400 XP")
}

func TestLongListOnACard(t *testing.T) {
	store := newBoardStore(t)
	event := addEvent(t, store, database.EventTypeBOTW, "Zulrah", weekSeven)
	gains(t, store, event, 22, 21, 20, 19, 18, 17, 16, 15, 14, 13, 12, 11)
	text := eventCard(t, store, pointsStart, event).Description
	if want := "🔟 **<@u9>** · 13 kills · +5,000 points\nand 2 more"; strings.Count(text, "<@") != 10 || !strings.HasSuffix(text, want) {
		t.Errorf("card = %s\nwant ten names and an end like %q", text, want)
	}
}

func TestLastWeekLine(t *testing.T) {
	type gain = map[string]int64 // by member
	for _, tt := range []struct {
		name        string
		boss, skill gain // nil if that event was not there
		want        string
	}{
		{"both", gain{"ada": 30, "bram": 20}, gain{"bram": 70000}, "🥇 Last week: **<@ada>** got the most Hespori kills, **<@bram>** the most Fishing XP"},
		{"one winner of both", gain{"ada": 30}, gain{"ada": 70000, "bram": 60000}, "🥇 Last week: **<@ada>** got the most Hespori kills and the most Fishing XP"},
		{"only a boss", gain{"ada": 30}, nil, "🥇 Last week: **<@ada>** got the most Hespori kills"},
		{"nobody reached the skill", gain{"ada": 30}, gain{"bram": 5}, "🥇 Last week: **<@ada>** got the most Hespori kills"},
		{"only a skill", nil, gain{"bram": 70000}, "🥇 Last week: **<@bram>** got the most Fishing XP"},
		{"a shared first place", gain{"ada": 30, "bram": 30}, gain{"cleo": 70000}, "🥇 Last week: **<@ada>** and **<@bram>** got the most Hespori kills, **<@cleo>** the most Fishing XP"},
		{"nobody", gain{}, gain{}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := newBoardStore(t)
			week := boardWeek{Week: competition.WeekOf(weekSeven)}
			add := func(eventType database.EventType, metric string, gains gain) {
				if gains == nil {
					return
				}
				event := addEvent(t, store, eventType, metric, weekSeven)
				for user, gain := range gains {
					addMember(t, store, user, event.ID, map[string]int64{metric + user: gain})
				}
				week.events = append(week.events, event)
			}
			add(database.EventTypeBOTW, "Hespori", tt.boss)
			add(database.EventTypeSOTW, "Fishing", tt.skill)
			if got, err := newTestBoard(store, pointsStart).lastWeekLine(t.Context(), week); err != nil || got != tt.want {
				t.Errorf("lastWeekLine() = %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

func TestPickedByVote(t *testing.T) {
	poll := func(favourite, repeat, mystery int) *database.MetricPoll {
		return &database.MetricPoll{FavouriteVotes: favourite, RepeatVotes: repeat, MysteryVotes: mystery}
	}
	for _, tt := range []struct {
		pickedBy database.PickedBy
		poll     *database.MetricPoll
		want     string
	}{
		{database.PickedByFavourite, poll(7, 4, 1), "Crowd favourite, 7 of 12 votes"},
		{database.PickedByRepeat, poll(1, 4, 1), "Run it back, 4 of 6 votes"},
		{database.PickedByMystery, poll(1, 1, 2), "Mystery pick, 2 of 4 votes"},
		{database.PickedByMystery, poll(2, 2, 0), "Mystery pick, because the vote was a tie"},
		{database.PickedByMystery, poll(2, 0, 2), "Mystery pick, because the vote was a tie"},
		{database.PickedByMystery, poll(0, 0, 0), "Mystery pick, because nobody voted"},
		{database.PickedByRepeat, nil, "Run it back"},
		{database.PickedByFavourite, nil, "Crowd favourite"},
		{database.PickedByMystery, nil, "Mystery pick"},
	} {
		if got := pickedByVote(tt.pickedBy, tt.poll); got != tt.want {
			t.Errorf("pickedByVote(%s, %+v) = %q, want %q", tt.pickedBy, tt.poll, got, tt.want)
		}
	}
}

func TestPickedLineFindsThePollOfTheWeek(t *testing.T) {
	store := newBoardStore(t)
	for i, votes := range []int{9, 3} {
		poll := &database.MetricPoll{GuildID: "g1", Type: database.EventTypeBOTW, ClosesAt: weekSeven.AddDate(0, 0, 7-7*i), Status: database.MetricPollClosed, RepeatMetric: "A", MysteryMetric: "B", RepeatVotes: votes}
		if err := store.CreateMetricPoll(t.Context(), poll); err != nil {
			t.Fatalf("CreateMetricPoll: %v", err)
		}
		if err := store.UpdateMetricPoll(t.Context(), poll); err != nil {
			t.Fatalf("UpdateMetricPoll: %v", err)
		}
	}
	event := addEvent(t, store, database.EventTypeBOTW, "Zulrah", weekSeven)
	for pickedBy, want := range map[database.PickedBy]string{
		database.PickedByRepeat:  "Run it back, 3 of 3 votes",
		database.PickedByRandom:  "Picked at random",
		database.PickedByAdmin:   "Picked by an admin",
		database.PickedByUnknown: "",
	} {
		event.PickedBy = pickedBy
		if got, err := newTestBoard(store, pointsStart).pickedLine(t.Context(), event); err != nil || got != want {
			t.Errorf("pickedLine(%q) = %q, %v, want %q", pickedBy, got, err, want)
		}
	}
}

func finishedCard(t *testing.T, store *database.SQLiteStore, events ...*database.Event) *discordgo.MessageEmbed {
	t.Helper()
	card, err := newTestBoard(store, pointsStart).finishedCard(t.Context(), boardWeek{competition.WeekOf(events[0].StartTime), events})
	if err != nil {
		t.Fatalf("finishedCard: %v", err)
	}
	return card
}

func TestFinishedCard(t *testing.T) {
	store := newBoardStore(t)
	event := func(eventType database.EventType, metric string, weeksLater int) *database.Event {
		return addEvent(t, store, eventType, metric, weekSeven.AddDate(0, 0, 7*weeksLater))
	}

	boss, skill := event(database.EventTypeBOTW, "Vorkath", 0), event(database.EventTypeSOTW, "Fishing", 0)
	gains(t, store, boss, 30, 30, 20, 10, 9) // u0 and u1 share the first place
	gains(t, store, skill, 60000, 70000, 80000, 55000, 0, 50000, 51000, 52000)
	card := finishedCard(t, store, boss, skill)
	if card.Title != "✅ Quarter 1, week 7" {
		t.Errorf("title = %q", card.Title)
	}
	wantText(t, "tie", card.Description,
		"🎯 **Vorkath** · 🥇 <@u0> and <@u1> · 🥉 <@u2>",
		"📚 **Fishing** · 🥇 <@u2> · 🥈 <@u1> · 🥉 <@u0>",
		"7 members reached a goal")

	boss, skill = event(database.EventTypeBOTW, "Vorkath", 1), event(database.EventTypeSOTW, "Fishing", 1)
	gains(t, store, boss, 30, 30, 30, 30, 30)
	wantText(t, "many share a medal", finishedCard(t, store, boss, skill).Description,
		"🎯 **Vorkath** · 🥇 <@u0>, <@u1>, <@u2> and 2 more",
		"📚 **Fishing** · Nobody reached the goal",
		"5 members reached a goal")

	boss, skill = event(database.EventTypeBOTW, "Vorkath", 2), event(database.EventTypeSOTW, "Fishing", 2)
	wantText(t, "nobody", finishedCard(t, store, boss, skill).Description,
		"🎯 **Vorkath** · Nobody reached the goal", "📚 **Fishing** · Nobody reached the goal")

	gains(t, store, boss, 11)
	wantText(t, "only one event, fewer than 3 winners", finishedCard(t, store, boss).Description,
		"🎯 **Vorkath** · 🥇 <@u0>", "1 member reached a goal")

	if warmUp := finishedCard(t, store, event(database.EventTypeBOTW, "Vorkath", -8)); warmUp.Title != "✅ Warm-up week" {
		t.Errorf("title of a week before the points = %q", warmUp.Title)
	}
}

func TestJoinNames(t *testing.T) {
	for want, names := range map[string][]string{
		"A": {"A"}, "A and B": {"A", "B"}, "A, B and C": {"A", "B", "C"}, "A, B, C and 1 more": {"A", "B", "C", "D"},
	} {
		if got := joinNames(names); got != want {
			t.Errorf("joinNames(%q) = %q, want %q", names, got, want)
		}
	}
}

func correctPoints(t *testing.T, store *database.SQLiteStore, user string, amount int, quarter competition.Quarter) {
	t.Helper()
	if err := store.SaveParticipant(t.Context(), &database.Participant{DiscordUserID: user, GuildID: "g1", TotalPointsBOTW: 999}); err != nil {
		t.Fatalf("SaveParticipant: %v", err)
	}
	if err := store.SavePointPayout(t.Context(), &database.PointPayout{GuildID: "g1", DiscordUserID: user, Source: database.PointSourceCorrection, Amount: amount, Quarter: quarter.String()}); err != nil {
		t.Fatalf("SavePointPayout: %v", err)
	}
}

func TestQuarterCard(t *testing.T) {
	store := newBoardStore(t)
	quarter := competition.QuarterOf(weekSeven)
	card := func() string {
		t.Helper()
		card, err := newTestBoard(store, pointsStart).quarterCard(t.Context(), "g1", quarter)
		if err != nil {
			t.Fatalf("quarterCard: %v", err)
		}
		if card.Title != "🏆 Most points in Quarter 1" {
			t.Errorf("title = %q", card.Title)
		}
		return card.Description
	}
	const intro = "The top 3 at the end win **30,000 / 20,000 / 10,000** extra points\n"
	const join = "\nMore points: a top 3 PB (`/submit-pb`) or a drop split (`/submit-split`)"

	correctPoints(t, store, "u1", 70000, competition.Quarter{Year: 2001, Number: 1}) // another quarter
	wantText(t, "empty", card(), intro, "Nobody has points yet", join)

	for user, amount := range map[string]int{"u1": 1500, "u2": 40, "u3": 40, "zero": 0, "below": -12} {
		correctPoints(t, store, user, amount, quarter)
	}
	wantText(t, "filled", card(), intro, "🥇 **<@u1>** · 1,500 points", "🥈 **<@u2>** · 40 points", "🥈 **<@u3>** · 40 points", join)

	for i := range 9 {
		correctPoints(t, store, fmt.Sprintf("x%d", i), 9000, quarter)
	}
	if got := card(); strings.Count(got, "<@") != 10 || !strings.HasSuffix(got, "🔟 **<@u1>** · 1,500 points\nand 2 more\n"+join) {
		t.Errorf("full card shows %d members, want the top 10:\n%s", strings.Count(got, "<@"), got)
	}
}

func TestWeekTitleCountsWithinTheQuarter(t *testing.T) {
	board := newTestBoard(newBoardStore(t), time.Date(2020, 1, 5, 0, 0, 0, 0, time.UTC))
	lengths := map[int]bool{}
	for year := 2026; year <= 2034; year++ {
		for number := 1; number <= 4; number++ {
			quarter := competition.Quarter{Year: year, Number: number}
			weeks := quarter.Weeks()
			lengths[weeks] = true
			first := competition.WeekOf(quarter.Start())
			last := competition.WeekOf(quarter.End()).Previous()
			if first.Number() != 1 || last.Number() != weeks || last.Quarter() != quarter {
				t.Errorf("%v runs from week %d to %d of %v, want 1 to %d", quarter, first.Number(), last.Number(), last.Quarter(), weeks)
			}
			if got, want := board.weekTitle(last), fmt.Sprintf("Quarter %d, week %d", number, weeks); got != want {
				t.Errorf("weekTitle = %q, want %q", got, want)
			}
		}
	}
	if !lengths[12] && !lengths[14] {
		t.Errorf("quarters have %v weeks, want the test to see other lengths than 13", lengths)
	}
}

// Discord allows 6,000 characters over all cards of a message, 4,096 per
// description and 2,000 for the text above them.
func TestWeeklyPostFitsWithFullListsAndLongNames(t *testing.T) {
	store := newBoardStore(t)
	first := competition.Quarter{Year: 2027, Number: 2}.Start() // also names the top 3 of the quarter before
	longID := func(i int) string { return fmt.Sprintf("%020d", i) }
	var events []*database.Event
	for week, start := range []time.Time{first.AddDate(0, 0, -7), first} {
		for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
			event := addEvent(t, store, eventType, "Thermonuclear smoke devil", start)
			event.BossesToTrack = `["Chambers of Xeric","Chambers of Xeric: Challenge Mode","Thermonuclear smoke devil"]`
			event.PickedBy = database.PickedByFavourite
			for i := range 100 {
				gain := int64(199_000_000)
				if i >= 50 {
					gain = 9
				}
				addMember(t, store, longID(i), event.ID, map[string]int64{fmt.Sprintf("%d %s %d", week, eventType, i): gain})
			}
			events = append(events, event)
		}
	}
	for i := range 100 {
		correctPoints(t, store, longID(i), 9_999_999, competition.QuarterOf(first))
		if err := store.SavePointPayout(t.Context(), &database.PointPayout{GuildID: "g1", DiscordUserID: longID(i), Source: database.PointSourceQuarterTop3, Amount: 10000, Quarter: competition.QuarterOf(first.AddDate(0, 0, -7)).String()}); err != nil {
			t.Fatalf("SavePointPayout: %v", err)
		}
	}
	board := newTestBoard(store, pointsStart)
	last, now := boardWeek{competition.WeekOf(first.AddDate(0, 0, -7)), events[:2]}, boardWeek{competition.WeekOf(first), events[2:]}
	content, cards, err := board.runningPost(t.Context(), &database.Guild{}, now, last)
	if err != nil {
		t.Fatalf("runningPost: %v", err)
	}
	finished, err := board.finishedCard(t.Context(), last)
	if err != nil {
		t.Fatalf("finishedCard: %v", err)
	}
	total := 0
	for _, card := range cards {
		total += utf8.RuneCountInString(card.Title) + utf8.RuneCountInString(card.Description)
		if card.Footer != nil {
			total += utf8.RuneCountInString(card.Footer.Text)
		}
	}
	t.Logf("text %d of 2,000, cards %d of 6,000, finished card %d", utf8.RuneCountInString(content), total, utf8.RuneCountInString(finished.Description))
	if len(cards) != 3 || total > 6000 || utf8.RuneCountInString(content) > 2000 || utf8.RuneCountInString(finished.Description) > 4096 {
		t.Errorf("the post does not fit: text %d, %d cards with %d characters", utf8.RuneCountInString(content), len(cards), total)
	}
	wantContains(t, "text", content, "# Quarter 2, week 1 of ", "🥇 Last week: ", "🏆 Quarter 1: 🥇 ", "and 47 more")
}

func TestMetricPictures(t *testing.T) {
	for _, tt := range []struct {
		eventType  database.EventType
		name, want string
	}{
		{database.EventTypeBOTW, "Kree'Arra", wikiImages + "thumb/Kree%27arra.png/280px-Kree%27arra.png"},
		{database.EventTypeSOTW, "Mining", wikiImages + "Mining_icon_%28detail%29.png"},
		{database.EventTypeSOTW, "sailing", wikiImages + "Sailing_icon.png"},
		{database.EventTypeBOTW, "Some new boss", ""},
		{database.EventTypeSOTW, "Vorkath", ""},
	} {
		if got := metricPicture(tt.eventType, tt.name); got != tt.want {
			t.Errorf("metricPicture(%s, %q) = %q, want %q", tt.eventType, tt.name, got, tt.want)
		}
	}
}
