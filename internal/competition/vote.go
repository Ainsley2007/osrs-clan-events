package competition

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"osrs-events/internal/database"
)

const (
	pollWindow = 48 * time.Hour // Friday 00:00 to Sunday 00:00 UTC
	// pollGiveUpAfter is how long after closing the bot keeps trying to read a
	// poll. Late votes no longer pick a boss or skill but still count as history.
	pollGiveUpAfter = 7 * 24 * time.Hour
	pollCallTimeout = 10 * time.Second
)

// ErrPollGone is returned by PollBoard.Poll when the poll message no longer exists.
var ErrPollGone = errors.New("poll message no longer exists")

// PollState is what Discord reports about a poll.
type PollState struct {
	Final  bool      // the poll is closed and Votes are the final counts
	EndsAt time.Time // on the bot's clock; zero if unknown
	Votes  []int     // per answer, in the order they were posted
}

// PollBoard is the Discord side of the weekly vote; package discord implements it.
type PollBoard interface {
	// PostPoll posts a single-choice poll. It must not retry: a request that
	// failed may still have reached Discord, and a retry would post a second poll.
	PostPoll(ctx context.Context, channelID, question string, answers []string, hours int) (messageID string, err error)
	// FindPoll returns the bot's recent poll with this question, or "".
	FindPoll(ctx context.Context, channelID, question string) (messageID string, err error)
	// Poll returns the poll's current state, or ErrPollGone if its message or
	// channel is deleted.
	Poll(ctx context.Context, channelID, messageID string) (*PollState, error)
	// EndPoll closes the poll now; the final counts may follow a moment later.
	EndPoll(ctx context.Context, channelID, messageID string) error
	// SendAdminLog posts a message to a guild's log channel.
	SendAdminLog(ctx context.Context, channelID, message string) error
}

// VoteService runs the weekly polls for the next boss and skill. OpenPolls and
// ClosePolls must not be called concurrently.
type VoteService struct {
	store          VoteStore
	configProvider OSRSConfigProvider
	board          PollBoard
	retryInterval  time.Duration
	logged         map[string]string // last problem logged per poll, so retries don't repeat it
	adminTold      map[string]bool   // polls whose posting problem reached the admins
}

// NewVoteService returns a VoteService.
func NewVoteService(store VoteStore, configProvider OSRSConfigProvider, board PollBoard) *VoteService {
	return &VoteService{
		store:          store,
		configProvider: configProvider,
		board:          board,
		retryInterval:  3 * time.Second,
		logged:         make(map[string]string),
		adminTold:      make(map[string]bool),
	}
}

// nextWeekStart returns the first Sunday 00:00 UTC after t.
func nextWeekStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day()+7-int(t.Weekday()), 0, 0, 0, 0, time.UTC)
}

// OpenPolls posts the polls that should be open at now and are not posted yet.
// The options are stored before posting, so retries and restarts reuse them.
func (s *VoteService) OpenPolls(ctx context.Context, now time.Time) {
	closesAt := nextWeekStart(now)
	if now.Before(closesAt.Add(-pollWindow)) {
		return
	}
	guildIDs, err := s.store.ListGuildIDs(ctx)
	if err != nil {
		log.Printf("Failed to list guilds for the weekly polls: %v", err)
		return
	}
	for _, guildID := range guildIDs {
		for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
			s.openPoll(ctx, now, guildID, eventType, closesAt)
		}
	}
}

// openPoll posts one poll if needed. Admins hear about a problem once, however
// often it is retried; the bot's log also gets every new reason.
func (s *VoteService) openPoll(ctx context.Context, now time.Time, guildID string, eventType database.EventType, closesAt time.Time) {
	key := fmt.Sprintf("open/%s/%s/%d", guildID, eventType, closesAt.Unix())
	posted, err := s.tryOpenPoll(ctx, now, guildID, eventType, closesAt)
	name := strings.ToUpper(string(eventType))
	if err != nil {
		if !s.adminTold[key] {
			message := fmt.Sprintf("⚠️ The %s poll could not be posted: %v. Trying again every minute until Sunday 00:00 UTC. If it never gets posted, the next week starts with a random draw.", name, err)
			s.adminTold[key] = s.adminLog(ctx, guildID, message) // also writes to the bot's log
		} else if s.logged[key] != err.Error() {
			log.Printf("[Guild %s] The %s poll still could not be posted: %v", guildID, name, err)
		}
		s.logged[key] = err.Error()
		return
	}
	if !posted {
		return
	}
	if s.adminTold[key] {
		s.adminLog(ctx, guildID, fmt.Sprintf("✅ The %s poll is posted now.", name))
	}
	delete(s.logged, key)
	delete(s.adminTold, key)
}

func (s *VoteService) tryOpenPoll(ctx context.Context, now time.Time, guildID string, eventType database.EventType, closesAt time.Time) (posted bool, err error) {
	current, err := s.store.ActiveEvent(ctx, guildID, eventType)
	if errors.Is(err, database.ErrNoActiveEvent) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load this week's event: %w", err)
	}
	if current.EndTime.Before(closesAt) {
		return false, nil // the poll belongs to the event that runs until closesAt
	}

	polls, err := s.store.MetricPolls(ctx, guildID, eventType)
	if err != nil {
		return false, fmt.Errorf("load polls: %w", err)
	}
	var poll *database.MetricPoll
	if i := slices.IndexFunc(polls, func(p *database.MetricPoll) bool { return p.ClosesAt.Equal(closesAt) }); i >= 0 {
		poll = polls[i]
	}
	if poll != nil && poll.Status != database.MetricPollDraft {
		return false, nil
	}

	question := pollQuestion(eventType, closesAt)
	if poll == nil {
		poll, err = s.draftPoll(ctx, current, closesAt)
		if err != nil {
			return false, err
		}
	} else {
		// An earlier attempt may have reached Discord without the bot knowing.
		poll.MessageID, err = s.board.FindPoll(ctx, poll.ChannelID, question)
		if err != nil {
			return false, fmt.Errorf("look for an earlier poll: %w", err)
		}
	}
	if poll.MessageID == "" {
		hours := int((closesAt.Sub(now) + time.Hour - 1) / time.Hour)
		poll.MessageID, err = s.board.PostPoll(ctx, poll.ChannelID, question, pollAnswers(poll), hours)
		if err != nil {
			return false, err
		}
	}
	poll.Status = database.MetricPollOpen
	if err := s.store.UpdateMetricPoll(ctx, poll); err != nil {
		return false, fmt.Errorf("save the posted poll: %w", err)
	}
	log.Printf("[Guild %s] Posted the %s poll, closing %s", guildID, eventType, closesAt.Format("2006-01-02 15:04"))
	return true, nil
}

// draftPoll picks and stores the options of a new poll. Its errors go to the
// admin log, so they must not name the Mystery Pick.
func (s *VoteService) draftPoll(ctx context.Context, current *database.Event, closesAt time.Time) (*database.MetricPoll, error) {
	guild, err := s.store.Guild(ctx, current.GuildID)
	if err != nil {
		return nil, fmt.Errorf("load guild: %w", err)
	}
	if guild.BOTWChannelID == "" {
		return nil, errors.New("the Boss of the Week channel is not set up")
	}
	pool, err := s.MetricNames(ctx, current.Type)
	if err != nil {
		return nil, err
	}
	if len(pool) == 0 {
		return nil, errors.New("the pool is empty")
	}
	scores, err := s.store.MetricScores(ctx, current.GuildID, current.Type)
	if err != nil {
		return nil, fmt.Errorf("load scores: %w", err)
	}
	events, err := s.store.AllEventsByGuildAndType(ctx, current.GuildID, current.Type)
	if err != nil {
		return nil, fmt.Errorf("load past events: %w", err)
	}

	favourite := crowdFavourite(pool, scores, current.MetricJSONID)
	poll := &database.MetricPoll{
		GuildID:         current.GuildID,
		Type:            current.Type,
		ClosesAt:        closesAt,
		ChannelID:       guild.BOTWChannelID,
		Status:          database.MetricPollDraft,
		FavouriteMetric: favourite,
		RepeatMetric:    current.MetricJSONID,
		MysteryMetric:   drawMystery(pool, lastMetricNames(events, recentEventsWeightWindow), favourite, current.MetricJSONID),
	}
	if err := s.store.CreateMetricPoll(ctx, poll); err != nil {
		return nil, fmt.Errorf("save poll: %w", err)
	}
	return poll, nil
}

// crowdFavourite returns the pool's highest scoring name other than current,
// or "" if none has a score. The first in the pool wins a tie.
func crowdFavourite(pool []string, scores map[string]int, current string) string {
	best, bestScore := "", 0
	for _, name := range pool {
		if score := scores[strings.ToLower(name)]; score > bestScore && !strings.EqualFold(name, current) {
			best, bestScore = name, score
		}
	}
	return best
}

// drawMystery makes the weighted random draw, leaving out the other options
// unless that empties the pool.
func drawMystery(pool, recentNames []string, others ...string) string {
	candidates := slices.DeleteFunc(slices.Clone(pool), func(name string) bool {
		return slices.ContainsFunc(others, func(other string) bool { return strings.EqualFold(name, other) })
	})
	if len(candidates) == 0 {
		candidates = pool
	}
	weights, total := metricPickWeights(candidates, recentNames, func(name string) string { return name })
	picked, _ := weightedPickFromWeights(candidates, weights, total)
	return *picked
}

func pollQuestion(eventType database.EventType, weekStart time.Time) string {
	what := "Boss"
	if eventType == database.EventTypeSOTW {
		what = "Skill"
	}
	return fmt.Sprintf("Next %s of the Week, from %s?", what, weekStart.Format("Sunday 2 January 2006"))
}

// pollAnswers lists the poll's options in the order that applyVotes expects.
func pollAnswers(p *database.MetricPoll) []string {
	answers := []string{"Run it back: " + p.RepeatMetric, "Mystery pick"}
	if p.FavouriteMetric != "" {
		answers = append([]string{"Crowd favourite: " + p.FavouriteMetric}, answers...)
	}
	return answers
}

func applyVotes(p *database.MetricPoll, votes []int) error {
	if want := len(pollAnswers(p)); len(votes) != want {
		return fmt.Errorf("poll has %d answers, want %d", len(votes), want)
	}
	if p.FavouriteMetric != "" {
		p.FavouriteVotes, votes = votes[0], votes[1:]
	}
	p.RepeatVotes, p.MysteryVotes = votes[0], votes[1]
	return nil
}

// ClosePolls ends the polls that are due at now and stores their final votes.
// It keeps retrying polls that Discord has not finalized yet for at most wait.
func (s *VoteService) ClosePolls(ctx context.Context, now time.Time, wait time.Duration) {
	polls, err := s.store.UnresolvedMetricPolls(ctx)
	if err != nil {
		log.Printf("Failed to load open polls: %v", err)
		return
	}
	due := slices.DeleteFunc(polls, func(p *database.MetricPoll) bool { return p.ClosesAt.After(now) })
	deadline := time.Now().Add(wait)
	for {
		var unresolved []*database.MetricPoll
		for _, p := range due {
			if !s.closePoll(ctx, now, p) {
				unresolved = append(unresolved, p)
			}
		}
		due = unresolved
		if len(due) == 0 || time.Now().Add(s.retryInterval).After(deadline) {
			return
		}
		select {
		case <-time.After(s.retryInterval):
		case <-ctx.Done():
			return
		}
	}
}

// closePoll tries to end the poll and store its votes. It reports whether the
// poll is resolved: its votes are stored, or it is marked as failed.
func (s *VoteService) closePoll(ctx context.Context, now time.Time, p *database.MetricPoll) bool {
	key := fmt.Sprintf("close/%d", p.ID)
	if err := s.tryClosePoll(ctx, now, p); err != nil {
		if s.logged[key] != err.Error() {
			s.logged[key] = err.Error()
			log.Printf("[Guild %s] Could not read the %s poll that closed %s: %v", p.GuildID, p.Type, p.ClosesAt.Format("2006-01-02 15:04"), err)
		}
		if !errors.Is(err, ErrPollGone) && now.Before(p.ClosesAt.Add(pollGiveUpAfter)) {
			return false
		}
		p.Status = database.MetricPollFailed
	}
	if err := s.store.UpdateMetricPoll(ctx, p); err != nil {
		log.Printf("[Guild %s] Failed to save the %s poll: %v", p.GuildID, p.Type, err)
		return false
	}
	delete(s.logged, key)
	return true
}

func (s *VoteService) tryClosePoll(ctx context.Context, now time.Time, p *database.MetricPoll) error {
	ctx, cancel := context.WithTimeout(ctx, pollCallTimeout)
	defer cancel()

	if p.MessageID == "" {
		messageID, err := s.board.FindPoll(ctx, p.ChannelID, pollQuestion(p.Type, p.ClosesAt))
		if err != nil {
			return err
		}
		if messageID == "" {
			return ErrPollGone
		}
		p.MessageID, p.Status = messageID, database.MetricPollOpen
	}
	state, err := s.board.Poll(ctx, p.ChannelID, p.MessageID)
	if err != nil {
		return err
	}
	if !state.Final {
		if state.EndsAt.IsZero() || state.EndsAt.After(now) {
			if err := s.board.EndPoll(ctx, p.ChannelID, p.MessageID); err != nil {
				return fmt.Errorf("end poll: %w", err)
			}
		}
		return errors.New("final results are not published yet")
	}
	if err := applyVotes(p, state.Votes); err != nil {
		return err
	}
	p.Status = database.MetricPollClosed
	return nil
}

// adminLog posts to the guild's log channel, if it has one, and to the log. It
// reports false if the message did not reach the channel.
func (s *VoteService) adminLog(ctx context.Context, guildID, message string) bool {
	log.Printf("[Guild %s] %s", guildID, message)
	guild, err := s.store.Guild(ctx, guildID)
	if err != nil {
		log.Printf("[Guild %s] Failed to load guild for log channel message: %v", guildID, err)
		return false
	}
	if guild.LogChannelID == "" {
		return true
	}
	if err := s.board.SendAdminLog(ctx, guild.LogChannelID, message); err != nil {
		log.Printf("[Guild %s] Failed to send to log channel %s: %v", guildID, guild.LogChannelID, err)
		return false
	}
	return true
}

// MetricNames returns the names in the current boss or skill pool.
func (s *VoteService) MetricNames(ctx context.Context, eventType database.EventType) ([]string, error) {
	config, err := s.configProvider.FetchOSRSConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetch OSRS config: %w", err)
	}
	var names []string
	if eventType == database.EventTypeBOTW {
		for _, boss := range config.Bosses {
			names = append(names, boss.Name)
		}
	} else {
		for _, skill := range config.Skills {
			names = append(names, skill.Name)
		}
	}
	return names, nil
}

// ForceNext makes name next week's boss or skill, whatever the poll says. It
// replaces an earlier forced pick. It returns ErrMetricNotInPool if name is not
// in the current pool.
func (s *VoteService) ForceNext(ctx context.Context, guildID string, eventType database.EventType, name string) (*database.ForcedMetric, error) {
	current, err := s.store.ActiveEvent(ctx, guildID, eventType)
	if errors.Is(err, database.ErrNoActiveEvent) {
		return nil, fmt.Errorf("no %s is running, so there is no next week to force", strings.ToUpper(string(eventType)))
	}
	if err != nil {
		return nil, fmt.Errorf("load this week's event: %w", err)
	}
	pool, err := s.MetricNames(ctx, eventType)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(pool, func(n string) bool { return strings.EqualFold(n, strings.TrimSpace(name)) })
	if i < 0 {
		return nil, fmt.Errorf("%q: %w", name, ErrMetricNotInPool)
	}
	forced := &database.ForcedMetric{GuildID: guildID, Type: eventType, WeekStart: current.EndTime, MetricJSONID: pool[i]}
	if err := s.store.SaveForcedMetric(ctx, forced); err != nil {
		return nil, fmt.Errorf("save forced pick: %w", err)
	}
	return forced, nil
}

// weekChoice is a candidate for next week's boss or skill. An empty metric
// means a random draw.
type weekChoice struct {
	metric   string
	pickedBy database.PickedBy
}

// weekChoices returns the picks for the week after ending, best first, and
// notes for the admin log if there is no usable poll result.
func (s *EventService) weekChoices(ctx context.Context, ending *database.Event) (choices []weekChoice, notes []string, err error) {
	forced, err := s.store.ForcedMetric(ctx, ending.GuildID, ending.Type)
	if err != nil && !errors.Is(err, database.ErrNotFound) {
		return nil, nil, fmt.Errorf("load forced pick: %w", err)
	}
	if err == nil && forced.WeekStart.Equal(ending.EndTime) {
		choices = append(choices, weekChoice{forced.MetricJSONID, database.PickedByAdmin})
	}

	polls, err := s.store.MetricPolls(ctx, ending.GuildID, ending.Type)
	if err != nil {
		return nil, nil, fmt.Errorf("load polls: %w", err)
	}
	i := slices.IndexFunc(polls, func(p *database.MetricPoll) bool {
		return p.ClosesAt.After(ending.StartTime) && !p.ClosesAt.After(ending.EndTime)
	})
	switch {
	case i < 0 || polls[i].MessageID == "":
		notes = append(notes, "no poll was posted")
	case polls[i].Status == database.MetricPollClosed:
		choices = append(choices, pollWinner(polls[i]))
	case polls[i].Status == database.MetricPollOpen:
		notes = append(notes, "the poll results were not available in time")
	default:
		notes = append(notes, "the poll could not be read, its message may be deleted")
	}
	return choices, notes, nil
}

// pollWinner returns the option with the most votes. A tie for first place or
// no votes gives the Mystery Pick.
func pollWinner(p *database.MetricPoll) weekChoice {
	switch {
	case p.FavouriteVotes > max(p.RepeatVotes, p.MysteryVotes):
		return weekChoice{p.FavouriteMetric, database.PickedByFavourite}
	case p.RepeatVotes > max(p.FavouriteVotes, p.MysteryVotes):
		return weekChoice{p.RepeatMetric, database.PickedByRepeat}
	default:
		return weekChoice{p.MysteryMetric, database.PickedByMystery}
	}
}
