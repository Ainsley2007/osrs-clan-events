package discord

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/devplayers"

	"github.com/bwmarrin/discordgo"
)

// eventBoard keeps the weekly post in the events channel: one message per week
// that shows the live standings, and the end result after the week.
type eventBoard struct {
	store    eventBoardStore
	points   *competition.PointsService
	api      api
	problems *problemLog
	locks    *guildLocks
	soon     *guildWorkDebouncer
}

// weeklyPostDelay is how long the weekly post waits for more approvals.
const weeklyPostDelay = 5 * time.Second

// eventBoardStore is the storage that eventBoard needs.
type eventBoardStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	AllEventsByGuildAndType(ctx context.Context, guildID string, eventType database.EventType) ([]*database.Event, error)
	MetricPolls(ctx context.Context, guildID string, eventType database.EventType) ([]*database.MetricPoll, error)
	WeeklyPosts(ctx context.Context, guildID string) ([]*database.WeeklyPost, error)
	SaveWeeklyPost(ctx context.Context, post *database.WeeklyPost) error
}

func newEventBoard(store eventBoardStore, points *competition.PointsService, api api, problems *problemLog) *eventBoard {
	b := &eventBoard{store: store, points: points, api: api, problems: problems, locks: newGuildLocks()}
	b.soon = newGuildWorkDebouncer(weeklyPostDelay, func(guildID string) {
		ctx, cancel := cmdContext()
		defer cancel()
		b.RefreshLeaderboards(ctx, guildID)
	})
	return b
}

// refreshSoon updates the weekly post once after a burst of approvals.
func (b *eventBoard) refreshSoon(guildID string) { b.soon.schedule(guildID) }

// stop cancels updates that wait. The next start makes up for them.
func (b *eventBoard) stop() { b.soon.stop() }

// RefreshLeaderboards updates the weekly post. Admins hear about problems.
func (b *eventBoard) RefreshLeaderboards(ctx context.Context, guildID string) {
	_, _ = b.Refresh(ctx, guildID)
}

// Refresh updates the post of the running week, or posts it if it is missing,
// and shrinks the posts of weeks that ended. It reports whether a week runs and
// has its post. Admins hear about problems.
func (b *eventBoard) Refresh(ctx context.Context, guildID string) (posted bool, err error) {
	unlock, err := b.locks.lock(ctx, guildID)
	if err != nil {
		return false, err
	}
	defer unlock()
	guild, err := b.store.Guild(ctx, guildID)
	if err != nil {
		return false, fmt.Errorf("get guild: %w", err)
	}
	if guild.EventsChannelID == "" {
		return false, nil // the setup posts it once it has made the channel
	}
	posted, err = b.refresh(ctx, guild)
	if err != nil {
		b.problems.Report(ctx, guildID, problemWeeklyPost, fmt.Sprintf("⚠️ The weekly post in <#%s> could not be updated: %v. The bot keeps trying.", guild.EventsChannelID, err))
		return false, err
	}
	b.problems.Solve(ctx, guildID, problemWeeklyPost, "✅ The weekly post is up to date again.")
	return posted, nil
}

// boardWeek is a week with its Boss and its Skill, in that order; one of them
// may be missing.
type boardWeek struct {
	competition.Week
	events []*database.Event
}

func (w boardWeek) isRunning() bool {
	return slices.ContainsFunc(w.events, func(e *database.Event) bool { return e.IsActive })
}

func (b *eventBoard) refresh(ctx context.Context, guild *database.Guild) (posted bool, err error) {
	weeks, err := b.weeks(ctx, guild.GuildID)
	if err != nil {
		return false, err
	}
	posts, err := b.store.WeeklyPosts(ctx, guild.GuildID)
	if err != nil {
		return false, fmt.Errorf("load weekly posts: %w", err)
	}

	var errs []error
	for _, post := range slices.Backward(posts) {
		week := weeks[post.WeekStart.Unix()]
		if post.Finished || week.isRunning() || len(week.events) == 0 {
			continue
		}
		if err := b.finishPost(ctx, post, week); err != nil {
			errs = append(errs, err)
		}
	}
	for _, week := range sortedWeeks(weeks) {
		if !week.isRunning() {
			continue
		}
		if err := b.keepPost(ctx, guild, posts, week, weeks[week.Previous().Start.Unix()]); err != nil {
			errs = append(errs, err)
		}
		posted = true
	}
	return posted, errors.Join(errs...)
}

// weeks returns the guild's weeks by the Unix time of their start.
func (b *eventBoard) weeks(ctx context.Context, guildID string) (map[int64]boardWeek, error) {
	weeks := make(map[int64]boardWeek)
	for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
		events, err := b.store.AllEventsByGuildAndType(ctx, guildID, eventType) // latest first
		if err != nil {
			return nil, fmt.Errorf("load the weeks: %w", err)
		}
		for _, event := range events {
			start := competition.WeekOf(event.StartTime)
			week := weeks[start.Start.Unix()]
			if slices.ContainsFunc(week.events, func(e *database.Event) bool { return e.Type == eventType }) {
				continue
			}
			week.Week = start
			week.events = append(week.events, event)
			weeks[start.Start.Unix()] = week
		}
	}
	return weeks, nil
}

func sortedWeeks(weeks map[int64]boardWeek) []boardWeek {
	sorted := make([]boardWeek, 0, len(weeks))
	for _, week := range weeks {
		sorted = append(sorted, week)
	}
	slices.SortFunc(sorted, func(a, b boardWeek) int { return a.Start.Compare(b.Start) })
	return sorted
}

func (b *eventBoard) finishPost(ctx context.Context, post *database.WeeklyPost, week boardWeek) error {
	card, err := b.finishedCard(ctx, week)
	if err != nil {
		return err
	}
	err = b.api.edit(ctx, post.ChannelID, post.MessageID, "", []*discordgo.MessageEmbed{card}, nil)
	if err != nil && !isGoneErr(err) {
		return fmt.Errorf("finish the post of last week: %w", err)
	}
	post.Finished = true
	return b.savePost(ctx, post)
}

func (b *eventBoard) keepPost(ctx context.Context, guild *database.Guild, posts []*database.WeeklyPost, week, previous boardWeek) error {
	content, cards, err := b.runningPost(ctx, guild, week, previous)
	if err != nil {
		return err
	}
	if i := slices.IndexFunc(posts, func(p *database.WeeklyPost) bool { return p.WeekStart.Equal(week.Start) }); i >= 0 {
		post := posts[i]
		err := b.api.edit(ctx, post.ChannelID, post.MessageID, content, cards, weeklyPostButtons())
		if err == nil && post.Finished {
			post.Finished = false
			return b.savePost(ctx, post)
		}
		if !isGoneErr(err) {
			return err
		}
		log.Printf("[Guild %s] The weekly post is gone, posting it again", guild.GuildID)
	}

	messageID, err := b.findPost(ctx, guild.EventsChannelID, posts, content)
	if err != nil {
		return err
	}
	if messageID == "" {
		message, err := b.api.send(ctx, guild.EventsChannelID, &discordgo.MessageSend{Content: content, Embeds: cards, Components: weeklyPostButtons()})
		if err != nil {
			return err
		}
		messageID = message.ID
	}
	log.Printf("[Guild %s] Posted the week of %s", guild.GuildID, week.Start.Format("2006-01-02"))
	return b.savePost(ctx, &database.WeeklyPost{GuildID: guild.GuildID, WeekStart: week.Start, ChannelID: guild.EventsChannelID, MessageID: messageID})
}

// findPost looks for a post with the same title that the bot does not know of.
// It exists if the bot never got the answer to an earlier attempt.
func (b *eventBoard) findPost(ctx context.Context, channelID string, posts []*database.WeeklyPost, content string) (string, error) {
	messages, err := b.api.latestMessages(ctx, channelID)
	if err != nil {
		return "", fmt.Errorf("look for an earlier post: %w", err)
	}
	title, _, _ := strings.Cut(content, "\n")
	for _, message := range messages {
		found, _, _ := strings.Cut(message.Content, "\n")
		known := slices.ContainsFunc(posts, func(p *database.WeeklyPost) bool { return p.MessageID == message.ID })
		if found == title && !known && b.api.isOwn(message) {
			return message.ID, nil
		}
	}
	return "", nil
}

// savePost also saves when ctx has timed out: the message exists on Discord.
func (b *eventBoard) savePost(ctx context.Context, post *database.WeeklyPost) error {
	if err := b.store.SaveWeeklyPost(context.WithoutCancel(ctx), post); err != nil {
		return fmt.Errorf("save weekly post: %w", err)
	}
	return nil
}

func (b *eventBoard) weekTitle(week competition.Week) string {
	if !b.points.Pays(week) {
		return "Warm-up week"
	}
	return fmt.Sprintf("Quarter %d, week %d", week.Quarter().Number, week.Number())
}

// runningPost builds the post of a week that runs.
func (b *eventBoard) runningPost(ctx context.Context, guild *database.Guild, week, previous boardWeek) (content string, cards []*discordgo.MessageEmbed, err error) {
	pays := b.points.Pays(week.Week)
	title := b.weekTitle(week.Week)
	if pays {
		title += fmt.Sprintf(" of %d", week.Quarter().Weeks())
	}
	var ends time.Time
	for _, event := range week.events {
		if event.IsActive && event.EndTime.After(ends) {
			ends = event.EndTime
		}
	}
	lines := []string{"# " + title, "⏳ Ends " + countdown(ends)}
	if guild.VoteOpen {
		lines = append(lines, "👉 Vote for next week in <#"+guild.VoteChannelID+">")
	}
	if !pays {
		lines = append(lines, pointsStartLine(b.points.Start()))
	}
	winners, err := b.lastWeekLine(ctx, previous)
	if err != nil {
		return "", nil, err
	}
	if winners != "" {
		lines = append(lines, winners)
	}
	if ended := week.Previous(); week.Number() == 1 && b.points.Pays(ended) {
		top3, err := b.points.QuarterWinners(ctx, week.events[0].GuildID, ended.Quarter())
		if err != nil {
			return "", nil, err
		}
		if len(top3) > 0 {
			lines = append(lines, fmt.Sprintf("🏆 Quarter %d: %s", ended.Quarter().Number, medalLine(top3,
				func(m competition.QuarterStanding) (int, string) {
					return m.Place, "**" + memberLabel(m.DiscordUserID) + "**"
				})))
		}
	}

	for _, event := range week.events {
		card, err := b.eventCard(ctx, event)
		if err != nil {
			return "", nil, err
		}
		cards = append(cards, card)
	}
	if pays {
		card, err := b.quarterCard(ctx, week.events[0].GuildID, week.Quarter())
		if err != nil {
			return "", nil, err
		}
		cards = append(cards, card)
	}
	return strings.Join(lines, "\n"), cards, nil
}

func pointsStartLine(start time.Time) string {
	if start.IsZero() {
		return "Points for the boss and the skill start later"
	}
	return "Points for the boss and the skill start " + countdown(start)
}

// countdown lets Discord count down to a time on the bot's clock.
func countdown(t time.Time) string {
	return fmt.Sprintf("<t:%d:R>", clock.ToReal(t).Unix())
}

// lastWeekLine names the winners of the week before, or returns "" if there
// are none.
func (b *eventBoard) lastWeekLine(ctx context.Context, previous boardWeek) (string, error) {
	type win struct {
		winners, most string
		shared        bool
	}
	var wins []win
	for _, event := range previous.events {
		result, err := b.points.WeekResult(ctx, event)
		if err != nil {
			return "", err
		}
		var names []string
		for _, member := range result.Reached {
			if member.Place == 1 {
				names = append(names, "**"+memberLabel(member.DiscordUserID)+"**")
			}
		}
		if len(names) == 0 {
			continue
		}
		unit := "kills"
		if event.Type == database.EventTypeSOTW {
			unit = "XP"
		}
		wins = append(wins, win{joinNames(names), "the most " + event.MetricJSONID + " " + unit, len(names) > 1})
	}
	if len(wins) == 0 {
		return "", nil
	}
	line := "🥇 Last week: " + wins[0].winners + " got " + wins[0].most
	if len(wins) == 1 {
		return line, nil
	}
	if wins[0].winners == wins[1].winners && !wins[0].shared {
		return line + " and " + wins[1].most, nil
	}
	return line + ", " + wins[1].winners + " " + wins[1].most, nil
}

const (
	maxListed     = 10 // members in a list
	maxOnTheWay   = 2
	maxMedalNames = 3
)

func (b *eventBoard) eventCard(ctx context.Context, event *database.Event) (*discordgo.MessageEmbed, error) {
	result, err := b.points.WeekResult(ctx, event)
	if err != nil {
		return nil, fmt.Errorf("get standings: %w", err)
	}
	picked, err := b.pickedLine(ctx, event)
	if err != nil {
		return nil, err
	}

	goal := "**Goal: " + formatGain(event.Type, result.Minimum) + "**"
	switch result.Status {
	case competition.WeekPays:
		goal += " for " + pointsText(result.MinimumPoints) + "\nTop 3 extra: " + prizeList(result.Top3Points)
	case competition.WeekAlreadyPaid:
		goal += "\nThe points of this week are paid already"
	}
	blocks := []string{goal}
	if len(result.Reached) == 0 {
		blocks = append(blocks, "Nobody reached the goal yet")
	} else {
		blocks = append(blocks, listTop(result.Reached, func(m competition.WeekStanding) string {
			line := fmt.Sprintf("%s **%s** · %s", placeEmoji(m.Place), memberLabel(m.DiscordUserID), formatGain(event.Type, m.Gain))
			if result.Status == competition.WeekPays {
				line += " · " + pointsWon(m.Points())
			}
			return line
		}))
	}
	if len(result.OnTheWay) > 0 {
		var parts []string
		for _, member := range result.OnTheWay[:min(len(result.OnTheWay), maxOnTheWay)] {
			parts = append(parts, memberLabel(member.DiscordUserID)+" "+formatGain(event.Type, member.Gain))
		}
		if more := len(result.OnTheWay) - maxOnTheWay; more > 0 {
			parts = append(parts, fmt.Sprintf("%d more", more))
		}
		blocks = append(blocks, "**On the way**\n"+strings.Join(parts, " · "))
	}

	card := &discordgo.MessageEmbed{
		Title:       truncateRunes("🎯 Boss of the Week: "+buildBossDisplayName(event), 256),
		Description: strings.Join(blocks, "\n\n"),
		Color:       0x00FF00,
	}
	if picked != "" {
		card.Footer = &discordgo.MessageEmbedFooter{Text: picked}
	}
	if event.Type == database.EventTypeSOTW {
		card.Title, card.Color = "📚 Skill of the Week: "+event.MetricJSONID, 0x0099FF
	}
	if picture := metricPicture(event.Type, event.MetricJSONID); picture != "" {
		card.Thumbnail = &discordgo.MessageEmbedThumbnail{URL: picture}
	}
	return card, nil
}

// listTop writes a line for each of the first members, and how many follow.
func listTop[M any](members []M, line func(M) string) string {
	var lines []string
	for _, member := range members[:min(len(members), maxListed)] {
		lines = append(lines, line(member))
	}
	if more := len(members) - maxListed; more > 0 {
		lines = append(lines, fmt.Sprintf("and %d more", more))
	}
	return strings.Join(lines, "\n")
}

// prizeList writes "3,000 / 2,000 / 1,000".
func prizeList(prizes [3]int) string {
	var parts []string
	for _, prize := range prizes {
		parts = append(parts, formatNumber(int64(prize)))
	}
	return strings.Join(parts, " / ")
}

// pickedLine tells who or what picked the event, or returns "" if that is not
// known.
func (b *eventBoard) pickedLine(ctx context.Context, event *database.Event) (string, error) {
	switch event.PickedBy {
	case database.PickedByFavourite, database.PickedByRepeat, database.PickedByMystery:
	default:
		return pickedByLabel(event.PickedBy), nil
	}
	polls, err := b.store.MetricPolls(ctx, event.GuildID, event.Type)
	if err != nil {
		return "", fmt.Errorf("load polls: %w", err)
	}
	for _, p := range polls {
		if p.Status == database.MetricPollClosed && !p.ClosesAt.After(event.StartTime) && p.ClosesAt.After(event.StartTime.AddDate(0, 0, -7)) {
			return pickedByVote(event.PickedBy, p), nil
		}
	}
	return pickedByVote(event.PickedBy, nil), nil
}

// pickedByVote describes the result of the poll, which is nil if it is not known.
func pickedByVote(pickedBy database.PickedBy, p *database.MetricPoll) string {
	option := pickedByLabel(pickedBy)
	if p == nil {
		return option
	}
	votes := map[database.PickedBy]int{
		database.PickedByFavourite: p.FavouriteVotes,
		database.PickedByRepeat:    p.RepeatVotes,
		database.PickedByMystery:   p.MysteryVotes,
	}[pickedBy]
	total := p.FavouriteVotes + p.RepeatVotes + p.MysteryVotes
	switch {
	case total == 0:
		return "Mystery pick, because nobody voted"
	case pickedBy == database.PickedByMystery && votes <= max(p.FavouriteVotes, p.RepeatVotes):
		return "Mystery pick, because the vote was a tie"
	}
	return fmt.Sprintf("%s, %d of %d votes", option, votes, total)
}

func (b *eventBoard) quarterCard(ctx context.Context, guildID string, quarter competition.Quarter) (*discordgo.MessageEmbed, error) {
	standings, err := b.points.QuarterStandings(ctx, guildID, quarter)
	if err != nil {
		return nil, err
	}
	list := "Nobody has points yet"
	if len(standings) > 0 {
		list = listTop(standings, func(m competition.QuarterStanding) string {
			return fmt.Sprintf("%s **%s** · %s", placeEmoji(m.Place), memberLabel(m.DiscordUserID), pointsText(m.Points))
		})
	}
	return &discordgo.MessageEmbed{
		Title: fmt.Sprintf("🏆 Most points in Quarter %d", quarter.Number),
		Description: "The top 3 at the end win **" + prizeList(competition.QuarterPrizes()) + "** extra points\n\n" +
			list + "\n\nMore points: a top 3 PB (`/submit-pb`) or a drop split (`/submit-split`)",
		Color: 0xFFD700,
	}, nil
}

// finishedCard shows the result of a week that ended.
func (b *eventBoard) finishedCard(ctx context.Context, week boardWeek) (*discordgo.MessageEmbed, error) {
	var lines []string
	reached := make(map[string]bool)
	for _, event := range week.events {
		result, err := b.points.WeekResult(ctx, event)
		if err != nil {
			return nil, err
		}
		for _, member := range result.Reached {
			reached[member.DiscordUserID] = true
		}
		icon := "🎯"
		if event.Type == database.EventTypeSOTW {
			icon = "📚"
		}
		medals := medalLine(result.Reached, func(m competition.WeekStanding) (int, string) { return m.Place, memberLabel(m.DiscordUserID) })
		lines = append(lines, fmt.Sprintf("%s **%s** · %s", icon, event.MetricJSONID, cmp.Or(medals, "Nobody reached the goal")))
	}
	switch len(reached) {
	case 0:
	case 1:
		lines = append(lines, "1 member reached a goal")
	default:
		lines = append(lines, fmt.Sprintf("%d members reached a goal", len(reached)))
	}
	return &discordgo.MessageEmbed{
		Title:       "✅ " + b.weekTitle(week.Week),
		Description: strings.Join(lines, "\n"),
		Color:       0x57F287,
	}, nil
}

// medalLine names who got gold, silver and bronze, from members sorted by
// place. It returns "" if nobody did.
func medalLine[M any](members []M, placeAndName func(M) (int, string)) string {
	var names [3][]string
	for _, member := range members {
		if place, name := placeAndName(member); place <= len(names) {
			names[place-1] = append(names[place-1], name)
		}
	}
	var parts []string
	for i, sharing := range names {
		if len(sharing) > 0 {
			parts = append(parts, placeEmoji(i+1)+" "+joinNames(sharing))
		}
	}
	return strings.Join(parts, " · ")
}

// joinNames writes "A", "A and B" or "A, B and C", and "A, B, C and 2 more" for
// a longer list.
func joinNames(names []string) string {
	last := names[len(names)-1]
	first := names[:len(names)-1]
	if more := len(names) - maxMedalNames; more > 0 {
		first, last = names[:maxMedalNames], fmt.Sprintf("%d more", more)
	}
	if len(first) == 0 {
		return last
	}
	return strings.Join(first, ", ") + " and " + last
}

// placeEmoji returns an emoji for a place up to 10, so that all lines of a list
// start at the same point.
func placeEmoji(place int) string {
	switch place {
	case 1:
		return "🥇"
	case 2:
		return "🥈"
	case 3:
		return "🥉"
	case 10:
		return "🔟"
	}
	return fmt.Sprintf("%d\ufe0f\u20e3", place)
}

func formatGain(eventType database.EventType, gain int64) string {
	switch {
	case eventType == database.EventTypeSOTW:
		return formatNumber(gain) + " XP"
	case gain == 1:
		return "1 kill"
	}
	return formatNumber(gain) + " kills"
}

// memberLabel mentions a member. Test players do not exist on Discord, so they
// get their plain name.
func memberLabel(discordUserID string) string {
	if name, ok := devplayers.Name(discordUserID); ok {
		return name
	}
	return "<@" + discordUserID + ">"
}

func buildBossDisplayName(event *database.Event) string {
	var bossesToTrack []string
	if err := json.Unmarshal([]byte(event.BossesToTrack), &bossesToTrack); err != nil || len(bossesToTrack) == 0 {
		return event.MetricJSONID
	}
	if len(bossesToTrack) == 1 {
		return bossesToTrack[0]
	}
	return strings.Join(bossesToTrack, " + ")
}

// pickedByLabel tells how a week's boss or skill was chosen, or returns "" if
// that is not known.
func pickedByLabel(pickedBy database.PickedBy) string {
	switch pickedBy {
	case database.PickedByAdmin:
		return "Picked by an admin"
	case database.PickedByFavourite:
		return "Crowd favourite"
	case database.PickedByRepeat:
		return "Run it back"
	case database.PickedByMystery:
		return "Mystery pick"
	case database.PickedByRandom:
		return "Picked at random"
	}
	return ""
}
