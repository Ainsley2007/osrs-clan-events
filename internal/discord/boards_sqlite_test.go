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

// wantCard checks everything that members read on a card.
func wantCard(t *testing.T, what string, card *discordgo.MessageEmbed, small, title, footer string, lines ...string) {
	t.Helper()
	got := []string{"", card.Title, ""}
	if card.Author != nil {
		got[0] = card.Author.Name
	}
	if card.Footer != nil {
		got[2] = card.Footer.Text
	}
	wantText(t, what, strings.Join(append(got, card.Description), "\n"), append([]string{small, title, footer}, lines...)...)
}

const (
	bossSmall, bossFooter   = "🎯 Boss of the Week", "Top 3 extra: 3,000 / 2,000 / 1,000"
	skillSmall, skillFooter = "📚 Skill of the Week", "Top 3 extra: 1,500 / 1,000 / 500"
)

func TestBossCard(t *testing.T) {
	store := newBoardStore(t)
	event := addEvent(t, store, database.EventTypeBOTW, "Zulrah", weekSeven)
	const goal = "**Goal: 10 kills** for 5,000 points"
	wantCard(t, "nobody yet", eventCard(t, store, pointsStart, event), bossSmall, "Zulrah", bossFooter, goal, "", "Nobody has kills yet")

	addMember(t, store, "low", event.ID, map[string]int64{"Low": 7})
	addMember(t, store, "down", event.ID, map[string]int64{"Down": -5})
	wantCard(t, "nobody reached the goal", eventCard(t, store, pointsStart, event), bossSmall, "Zulrah", bossFooter, goal, "", "▫️ <@low> · 7 kills")

	addMember(t, store, "multi", event.ID, map[string]int64{"Main": 1200, "Alt": 4, "Shrunk": -40}) // a drop counts as 0
	addMember(t, store, "tie-b", event.ID, map[string]int64{"Bee": 15})
	addMember(t, store, "tie-a", event.ID, map[string]int64{"Ay": 15})
	card := eventCard(t, store, pointsStart, event)
	four := []string{goal, "", "🥇 <@multi> · 1,204 kills", "🥈 <@tie-a> · 15 kills", "🥈 <@tie-b> · 15 kills", "▫️ <@low> · 7 kills"}
	wantCard(t, "a shared place", card, bossSmall, "Zulrah", bossFooter, four...)
	if want := "https://oldschool.runescape.wiki/images/thumb/Zulrah_%28serpentine%29.png/280px-Zulrah_%28serpentine%29.png"; card.Thumbnail == nil || card.Thumbnail.URL != want {
		t.Errorf("picture = %+v, want %s", card.Thumbnail, want)
	}
	if card.Color != 0x00FF00 {
		t.Errorf("colour = %x", card.Color)
	}

	addMember(t, store, "one", event.ID, map[string]int64{"One": 1})
	wantCard(t, "five names", eventCard(t, store, pointsStart, event), bossSmall, "Zulrah", bossFooter, append(four, "▫️ <@one> · 1 kill")...)
	addMember(t, store, "zero", event.ID, map[string]int64{"Zero": 1})
	wantCard(t, "six names", eventCard(t, store, pointsStart, event), bossSmall, "Zulrah", bossFooter, append(four, "▫️ <@one> · 1 kill", "and 1 more")...)

	event.BossesToTrack = `["Dagannoth Prime","Dagannoth Rex","Dagannoth Supreme"]`
	if card := eventCard(t, store, pointsStart, event); card.Title != "Dagannoth Prime + Dagannoth Rex + Dagannoth Supreme" {
		t.Errorf("title of a group = %q", card.Title)
	}
}

func TestManyMembersReachedTheGoal(t *testing.T) {
	store := newBoardStore(t)
	event := addEvent(t, store, database.EventTypeBOTW, "Zulrah", weekSeven)
	gains(t, store, event, 22, 21, 20, 19, 18, 17, 16, 15, 14, 13, 12, 11, 3, 2)
	wantCard(t, "card", eventCard(t, store, pointsStart, event), bossSmall, "Zulrah", bossFooter, "**Goal: 10 kills** for 5,000 points", "",
		"🥇 <@u0> · 22 kills", "🥈 <@u1> · 21 kills", "🥉 <@u2> · 20 kills", "4️⃣ <@u3> · 19 kills", "5️⃣ <@u4> · 18 kills", "and 9 more")
}

func TestSkillCard(t *testing.T) {
	store := newBoardStore(t)
	event := addEvent(t, store, database.EventTypeSOTW, "Slayer", weekSeven)
	const goal = "**Goal: 50K XP**"
	wantCard(t, "nobody yet", eventCard(t, store, pointsStart, event), skillSmall, "Slayer", skillFooter, goal+" for 2,000 points", "", "Nobody has XP yet")

	gains(t, store, event, 2_199_999, 90_000, 49_999, 400)
	list := []string{"", "🥇 <@u0> · 2.1M XP", "🥈 <@u1> · 90K XP", "▫️ <@u2> · 49K XP", "▫️ <@u3> · 400 XP"}
	card := eventCard(t, store, pointsStart, event)
	wantCard(t, "Skill card", card, skillSmall, "Slayer", skillFooter, append([]string{goal + " for 2,000 points"}, list...)...)
	if card.Thumbnail == nil || card.Color != 0x0099FF {
		t.Errorf("card = %+v, want the picture of Slayer and blue", card)
	}
	wantCard(t, "warm-up card", eventCard(t, store, time.Time{}, event), skillSmall, "Slayer", "", append([]string{goal}, list...)...)

	if _, err := competition.NewPointsService(store, pointsStart).PayWeek(t.Context(), event); err != nil {
		t.Fatalf("PayWeek: %v", err)
	}
	wantCard(t, "card of a paid week", eventCard(t, store, pointsStart, event), skillSmall, "Slayer", "",
		append([]string{goal, "The points of this week are paid already"}, list...)...)
}

func TestShortNumbers(t *testing.T) {
	const boss, skill = database.EventTypeBOTW, database.EventTypeSOTW
	for _, tt := range []struct {
		eventType  database.EventType
		n          int64
		gain, goal string
	}{
		{boss, 0, "0 kills", "0 kills"},
		{boss, 1, "1 kill", "1 kill"},
		{boss, 1204, "1,204 kills", "1,204 kills"},
		{boss, 12_345, "12,345 kills", "12,345 kills"},
		{skill, 0, "0 XP", "0 XP"},
		{skill, 999, "999 XP", "999 XP"},
		{skill, 9_400, "9,400 XP", "9,400 XP"},
		{skill, 9_999, "9,999 XP", "9,999 XP"},
		{skill, 10_000, "10K XP", "10K XP"},
		{skill, 10_999, "10K XP", "10,999 XP"},
		{skill, 299_999, "299K XP", "299,999 XP"},
		{skill, 300_000, "300K XP", "300K XP"},
		{skill, 857_900, "857K XP", "857,900 XP"},
		{skill, 999_000, "999K XP", "999K XP"},
		{skill, 999_999, "999K XP", "999,999 XP"},
		{skill, 1_000_000, "1M XP", "1M XP"},
		{skill, 1_099_999, "1M XP", "1,099,999 XP"},
		{skill, 1_100_000, "1.1M XP", "1.1M XP"},
		{skill, 1_250_000, "1.2M XP", "1,250,000 XP"},
		{skill, 1_499_999, "1.4M XP", "1,499,999 XP"},
		{skill, 1_500_000, "1.5M XP", "1.5M XP"},
		{skill, 13_034_431, "13M XP", "13,034,431 XP"},
		{skill, 1_234_567_890, "1,234.5M XP", "1,234,567,890 XP"},
	} {
		if gain, goal := formatGain(tt.eventType, tt.n), formatGoal(tt.eventType, tt.n); gain != tt.gain || goal != tt.goal {
			t.Errorf("%s %d = %q and as a goal %q, want %q and %q", tt.eventType, tt.n, gain, goal, tt.gain, tt.goal)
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
	check := func(what string, lines ...string) {
		t.Helper()
		card, err := newTestBoard(store, pointsStart).quarterCard(t.Context(), "g1", quarter)
		if err != nil {
			t.Fatalf("quarterCard: %v", err)
		}
		wantCard(t, what, card, "", "🏆 Most points in Quarter 1", "Top 3 at the end: 30,000 / 20,000 / 10,000 extra", lines...)
	}
	correctPoints(t, store, "u1", 70000, competition.Quarter{Year: 2001, Number: 1}) // another quarter
	check("empty", "Nobody has points yet")

	for user, amount := range map[string]int{"u1": 1500, "u2": 40, "u3": 40, "zero": 0, "below": -12} {
		correctPoints(t, store, user, amount, quarter)
	}
	check("filled", "🥇 <@u1> · 1,500", "🥈 <@u2> · 40", "🥈 <@u3> · 40")

	correctPoints(t, store, "a", 22_000, quarter)
	correctPoints(t, store, "b", 21_000, quarter)
	check("five names", "🥇 <@a> · 22,000", "🥈 <@b> · 21,000", "🥉 <@u1> · 1,500", "4️⃣ <@u2> · 40", "4️⃣ <@u3> · 40")
	correctPoints(t, store, "c", 1, quarter)
	check("six names", "🥇 <@a> · 22,000", "🥈 <@b> · 21,000", "🥉 <@u1> · 1,500", "4️⃣ <@u2> · 40", "4️⃣ <@u3> · 40", "and 1 more")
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
	first := competition.Quarter{Year: 2027, Number: 2}.Start()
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
	}
	board := newTestBoard(store, pointsStart)
	last, now := boardWeek{competition.WeekOf(first.AddDate(0, 0, -7)), events[:2]}, boardWeek{competition.WeekOf(first), events[2:]}
	content, cards, err := board.runningPost(t.Context(), &database.Guild{VoteOpen: true, VoteChannelID: longID(1)}, now)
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
		if card.Author != nil {
			total += utf8.RuneCountInString(card.Author.Name)
		}
		if card.Footer != nil {
			total += utf8.RuneCountInString(card.Footer.Text)
		}
	}
	t.Logf("text %d of 2,000, cards %d of 6,000, finished card %d", utf8.RuneCountInString(content), total, utf8.RuneCountInString(finished.Description))
	if len(cards) != 3 || total > 6000 || utf8.RuneCountInString(content) > 2000 || utf8.RuneCountInString(finished.Description) > 4096 {
		t.Errorf("the post does not fit: text %d, %d cards with %d characters", utf8.RuneCountInString(content), len(cards), total)
	}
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
