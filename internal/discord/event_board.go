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
	"sync"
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
	pictures *pictures
	locks    *guildLocks
	soon     *guildWorkDebouncer

	winnersSince sync.Map // guild ID to since when, in real time, Discord answers but the post about winners fails
}

// weeklyPostDelay is how long the weekly post waits for more approvals.
const weeklyPostDelay = 5 * time.Second

// winnersWait is how long the post of a new week waits for a post about winners
// that gets no answer, so that it normally comes below that.
const winnersWait = 5 * time.Minute

// eventBoardStore is the storage that eventBoard needs.
type eventBoardStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	AllEventsByGuildAndType(ctx context.Context, guildID string, eventType database.EventType) ([]*database.Event, error)
	WeeklyPosts(ctx context.Context, guildID string) ([]*database.WeeklyPost, error)
	SaveWeeklyPost(ctx context.Context, post *database.WeeklyPost) error
	WinnersPosts(ctx context.Context, guildID string) (due, messageIDs []string, err error)
	SaveWinnersPost(ctx context.Context, guildID, quarter, messageID string) error
}

func newEventBoard(store eventBoardStore, points *competition.PointsService, api api, problems *problemLog, pools competition.OSRSConfigProvider) *eventBoard {
	b := &eventBoard{store: store, points: points, api: api, problems: problems, pictures: newPictures(pools), locks: newGuildLocks()}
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
	began := realNow()
	winnersErr := b.postWinners(ctx, guild)
	if winnersErr != nil {
		errs = append(errs, winnersErr)
	}
	isNew := func(week boardWeek) bool {
		return week.isRunning() && !slices.ContainsFunc(posts, func(p *database.WeeklyPost) bool { return p.WeekStart.Equal(week.Start) })
	}
	if b.mustWaitForWinners(guild.GuildID, began, winnersErr) && slices.ContainsFunc(sortedWeeks(weeks), isNew) {
		return false, errors.Join(errs...)
	}
	for _, week := range sortedWeeks(weeks) {
		if !week.isRunning() {
			continue
		}
		if err := b.keepPost(ctx, guild, posts, week); err != nil {
			errs = append(errs, err)
		}
		posted = true
	}
	return posted, errors.Join(errs...)
}

// mustWaitForWinners reports whether the post of a new week must wait, after an
// attempt to post winners that began at a real time and ended with err.
func (b *eventBoard) mustWaitForWinners(guildID string, began time.Time, err error) bool {
	if err == nil || isRefused(err) {
		b.winnersSince.Delete(guildID)
		return false
	}
	if errors.As(err, new(*cannotLookError)) {
		return true // all of Discord may be away, and the winners can still come first
	}
	since, _ := b.winnersSince.LoadOrStore(guildID, began)
	return realNow().Sub(since.(time.Time)) < winnersWait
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

func (b *eventBoard) keepPost(ctx context.Context, guild *database.Guild, posts []*database.WeeklyPost, week boardWeek) error {
	content, cards, err := b.runningPost(ctx, guild, week)
	if err != nil {
		return err
	}
	if i := slices.IndexFunc(posts, func(p *database.WeeklyPost) bool { return p.WeekStart.Equal(week.Start) }); i >= 0 {
		post := posts[i]
		err := b.pictures.withoutRefused(cards, func(cards []*discordgo.MessageEmbed) error {
			return b.api.edit(ctx, post.ChannelID, post.MessageID, content, cards, weeklyPostButtons())
		})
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
		err := b.pictures.withoutRefused(cards, func(cards []*discordgo.MessageEmbed) error {
			message, err := b.api.send(ctx, guild.EventsChannelID, &discordgo.MessageSend{Content: content, Embeds: cards, Components: weeklyPostButtons()})
			if err == nil {
				messageID = message.ID
			}
			return err
		})
		if err != nil {
			return err
		}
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
func (b *eventBoard) runningPost(ctx context.Context, guild *database.Guild, week boardWeek) (content string, cards []*discordgo.MessageEmbed, err error) {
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

const (
	maxListed     = 5 // members on a card
	maxMedalNames = 3
)

func (b *eventBoard) eventCard(ctx context.Context, event *database.Event) (*discordgo.MessageEmbed, error) {
	result, err := b.points.WeekResult(ctx, event)
	if err != nil {
		return nil, fmt.Errorf("get standings: %w", err)
	}
	goal := "**Goal: " + formatGoal(event.Type, result.Minimum) + "**"
	switch result.Status {
	case competition.WeekPays:
		goal += " for " + pointsText(result.MinimumPoints)
	case competition.WeekAlreadyPaid:
		goal += "\nThe points of this week are paid already"
	}
	card := &discordgo.MessageEmbed{
		Author: &discordgo.MessageEmbedAuthor{Name: "🎯 Boss of the Week"},
		Title:  truncateRunes(buildBossDisplayName(event), 256),
		Color:  0x00FF00,
	}
	list := "Nobody has kills yet"
	if event.Type == database.EventTypeSOTW {
		card.Author.Name, card.Title, card.Color = "📚 Skill of the Week", event.MetricJSONID, 0x0099FF
		list = "Nobody has XP yet"
	}
	if members := slices.Concat(result.Reached, result.OnTheWay); len(members) > 0 {
		list = listTop(members, func(m competition.WeekStanding) string {
			place := "▫️"
			if m.Place > 0 {
				place = placeEmoji(m.Place)
			}
			return place + " " + memberLabel(m.DiscordUserID) + " · " + formatGain(event.Type, m.Gain)
		})
	}
	card.Description = goal + "\n\n" + list
	if result.Status == competition.WeekPays {
		card.Footer = &discordgo.MessageEmbedFooter{Text: "Top 3 extra: " + prizeList(result.Top3Points)}
	}
	if picture := b.pictures.link(ctx, event.Type, event.MetricJSONID); picture != "" {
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

func (b *eventBoard) quarterCard(ctx context.Context, guildID string, quarter competition.Quarter) (*discordgo.MessageEmbed, error) {
	standings, err := b.points.QuarterStandings(ctx, guildID, quarter)
	if err != nil {
		return nil, err
	}
	list := "Nobody has points yet"
	if len(standings) > 0 {
		list = listTop(standings, func(m competition.QuarterStanding) string {
			return placeEmoji(m.Place) + " " + memberLabel(m.DiscordUserID) + " · " + formatNumber(int64(m.Points))
		})
	}
	return &discordgo.MessageEmbed{
		Title:       fmt.Sprintf("🏆 Most points in Quarter %d", quarter.Number),
		Description: list,
		Color:       0xFFD700,
		Footer:      &discordgo.MessageEmbedFooter{Text: "Top 3 at the end: " + prizeList(competition.QuarterPrizes()) + " extra"},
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

// formatGain writes kills in full and XP short. Short XP is rounded down, so that
// it never looks like the goal before that is reached.
func formatGain(eventType database.EventType, gain int64) string {
	if eventType == database.EventTypeSOTW {
		return shortXP(gain) + " XP"
	}
	return formatGoal(eventType, gain)
}

// formatGoal writes kills or XP without rounding: short if that is exact, and
// in full otherwise.
func formatGoal(eventType database.EventType, goal int64) string {
	switch {
	case eventType == database.EventTypeSOTW && (goal < 1_000_000 && goal%1000 == 0 || goal%100_000 == 0):
		return shortXP(goal) + " XP"
	case eventType == database.EventTypeSOTW:
		return formatNumber(goal) + " XP"
	case goal == 1:
		return "1 kill"
	}
	return formatNumber(goal) + " kills"
}

// shortXP writes 9,400, 857K, 2.1M and 13M, rounded down.
func shortXP(xp int64) string {
	switch {
	case xp < 10_000:
		return formatNumber(xp)
	case xp < 1_000_000:
		return formatNumber(xp/1000) + "K"
	}
	millions, tenth := formatNumber(xp/1_000_000), xp/100_000%10
	if tenth == 0 {
		return millions + "M"
	}
	return fmt.Sprintf("%s.%dM", millions, tenth)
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
