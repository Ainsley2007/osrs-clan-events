package competition

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/usererr"
)

const (
	pollWindow = 48 * time.Hour // Friday 00:00 to Sunday 00:00 UTC
	// pollGiveUpAfter is how long after closing the bot keeps trying to read a
	// poll. Late votes no longer pick a boss or skill but still count as history.
	pollGiveUpAfter = 7 * 24 * time.Hour
	pollCallTimeout = 10 * time.Second
	// pollResultLate is how long after closing the admins hear that the result
	// of a poll is still missing.
	pollResultLate = 10 * time.Minute
	// pollResultMessageWait is how long after closing the bot looks for the
	// message that Discord posts about the result of a poll.
	pollResultMessageWait = time.Hour
	// usedPollWait is how long after closing a used poll stays while members
	// still see the channel for the vote, because they may never see it empty.
	usedPollWait = time.Hour
)

// ErrPollGone is returned by PollBoard.Poll when the poll message no longer exists.
var ErrPollGone = errors.New("poll message no longer exists")

// ErrPollRemovalRefused is returned by PollBoard.RemovePoll when trying again
// does not help.
var ErrPollRemovalRefused = errors.New("refused by Discord")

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
	// FindPoll returns the bot's recent poll with this question, or "". It
	// leaves out the known messages: a question comes back every quarter.
	FindPoll(ctx context.Context, channelID, question string, known []string) (messageID string, err error)
	// Poll returns the poll's current state, or ErrPollGone if its message or
	// channel is deleted.
	Poll(ctx context.Context, channelID, messageID string) (*PollState, error)
	// EndPoll closes the poll now; the final counts may follow a moment later.
	EndPoll(ctx context.Context, channelID, messageID string) error
	// RemovePoll deletes the poll and the message about its result that Discord
	// posts by itself. That message may come a moment after the poll closes, so
	// it reports whether it was there. It returns ErrPollRemovalRefused if the
	// bot may not delete them.
	RemovePoll(ctx context.Context, channelID, messageID string) (resultRemoved bool, err error)
	// IsVisible reports whether members see the channel, as far as the bot may know.
	IsVisible(ctx context.Context, channelID string) (bool, error)
}

// ProblemLog tells the admins of a guild about problems, once per problem;
// package discord implements it. A failure to do so is not the caller's concern.
type ProblemLog interface {
	// Report tells about a problem unless the admins already know. The problem
	// is a stable name for it.
	Report(ctx context.Context, guildID, problem, message string)
	// Solve tells that a problem is over if the admins know about it.
	Solve(ctx context.Context, guildID, problem, message string)
	// ReportMissingAccounts tells about the accounts that are not on the
	// hiscores, once each until they are found again.
	ReportMissingAccounts(ctx context.Context, guildID string, missing []*database.MissingAccountNotification)
}

// VoteService runs the weekly polls for the next boss and skill. OpenPolls,
// ClosePolls and RemoveUsedPolls must not be called concurrently.
type VoteService struct {
	store          VoteStore
	configProvider OSRSConfigProvider
	board          PollBoard
	problems       ProblemLog
	retryInterval  time.Duration
	logged         map[string]string // last problem logged per poll, so retries don't repeat it
}

// NewVoteService returns a VoteService.
func NewVoteService(store VoteStore, configProvider OSRSConfigProvider, board PollBoard, problems ProblemLog) *VoteService {
	return &VoteService{
		store:          store,
		configProvider: configProvider,
		board:          board,
		problems:       problems,
		retryInterval:  3 * time.Second,
		logged:         make(map[string]string),
	}
}

// nextWeekStart returns the first Sunday 00:00 UTC after t.
func nextWeekStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day()+7-int(t.Weekday()), 0, 0, 0, 0, time.UTC)
}

// OpenPolls posts the polls that should be open at now and are not posted yet.
// There is none for a metric that an admin picked already. It returns the guilds
// that got a poll.
// The options are stored before posting, so retries and restarts reuse them.
func (s *VoteService) OpenPolls(ctx context.Context, now time.Time) (postedIn []string) {
	closesAt := nextWeekStart(now)
	if now.Before(closesAt.Add(-pollWindow)) {
		return nil
	}
	guildIDs, err := s.store.ListGuildIDs(ctx)
	if err != nil {
		log.Printf("Failed to list guilds for the weekly polls: %v", err)
		return nil
	}
	for _, guildID := range guildIDs {
		boss := s.openPoll(ctx, now, guildID, database.EventTypeBOTW, closesAt)
		skill := s.openPoll(ctx, now, guildID, database.EventTypeSOTW, closesAt)
		if boss || skill {
			postedIn = append(postedIn, guildID)
		}
	}
	return postedIn
}

// openPoll reports whether it posted the poll now.
func (s *VoteService) openPoll(ctx context.Context, now time.Time, guildID string, eventType database.EventType, closesAt time.Time) (isNew bool) {
	problem := fmt.Sprintf("poll-open/%s/%d", eventType, closesAt.Unix())
	posted, isNew, err := s.tryOpenPoll(ctx, now, guildID, eventType, closesAt)
	poll := "poll for the " + weekName(eventType)
	switch {
	case err != nil:
		s.problems.Report(ctx, guildID, problem, fmt.Sprintf("⚠️ The %s could not be posted: %v. The bot keeps trying. Without a poll the next %s is random.", poll, err, metricKind(eventType)))
	case posted:
		s.problems.Solve(ctx, guildID, problem, fmt.Sprintf("✅ The %s is posted now", poll))
	}
	return isNew
}

// tryOpenPoll reports whether the poll of the week is posted, and whether that
// is new.
func (s *VoteService) tryOpenPoll(ctx context.Context, now time.Time, guildID string, eventType database.EventType, closesAt time.Time) (posted, isNew bool, err error) {
	current, err := s.store.ActiveEvent(ctx, guildID, eventType)
	if errors.Is(err, database.ErrNoActiveEvent) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("load this week's event: %w", err)
	}
	if current.EndTime.Before(closesAt) {
		return false, false, nil // the poll belongs to the event that runs until closesAt
	}

	polls, err := s.store.MetricPolls(ctx, guildID, eventType)
	if err != nil {
		return false, false, fmt.Errorf("load polls: %w", err)
	}
	var poll *database.MetricPoll
	if i := slices.IndexFunc(polls, func(p *database.MetricPoll) bool { return p.ClosesAt.Equal(closesAt) }); i >= 0 {
		poll = polls[i]
	}
	if poll != nil && poll.Status != database.MetricPollDraft {
		return poll.Status == database.MetricPollOpen, false, nil
	}
	forced, err := forcedFor(ctx, s.store, guildID, eventType, closesAt)
	if err != nil {
		return false, false, err
	}

	question := pollQuestion(eventType, closesAt)
	if poll == nil {
		if forced != nil {
			return false, false, nil
		}
		poll, err = s.draftPoll(ctx, current, closesAt)
		if err != nil {
			return false, false, err
		}
	} else {
		// An earlier attempt may have reached Discord without the bot knowing.
		poll.MessageID, err = s.board.FindPoll(ctx, poll.ChannelID, question, messageIDs(polls))
		if err != nil {
			return false, false, fmt.Errorf("look for an earlier poll: %w", err)
		}
		if poll.MessageID == "" && forced != nil {
			return false, false, s.dropDraft(ctx, poll)
		}
		if poll.MessageID == "" {
			if err := s.moveDraft(ctx, poll); err != nil {
				return false, false, err
			}
		}
	}
	if poll.MessageID == "" {
		hours := int((closesAt.Sub(now) + time.Hour - 1) / time.Hour)
		poll.MessageID, err = s.board.PostPoll(ctx, poll.ChannelID, question, pollAnswers(poll), hours)
		if err != nil {
			return false, false, err
		}
	}
	poll.Status = database.MetricPollOpen
	if err := s.store.UpdateMetricPoll(ctx, poll); err != nil {
		return false, false, fmt.Errorf("save the posted poll: %w", err)
	}
	log.Printf("[Guild %s] Posted the %s poll, closing %s", guildID, eventType, closesAt.Format("2006-01-02 15:04"))
	return true, true, nil
}

// dropDraft gives up on a poll that is not posted, because an admin picked the
// metric. Nobody saw the poll, so nobody has to hear about it.
func (s *VoteService) dropDraft(ctx context.Context, poll *database.MetricPoll) error {
	poll.Status, poll.MessageRemoved = database.MetricPollFailed, true
	if err := s.store.UpdateMetricPoll(ctx, poll); err != nil {
		return fmt.Errorf("save poll: %w", err)
	}
	return nil
}

// moveDraft makes sure that a poll that is not posted yet goes to the current
// vote channel.
func (s *VoteService) moveDraft(ctx context.Context, poll *database.MetricPoll) error {
	channelID, err := s.voteChannel(ctx, poll.GuildID)
	if err != nil || channelID == poll.ChannelID {
		return err
	}
	poll.ChannelID = channelID
	if err := s.store.UpdateMetricPoll(ctx, poll); err != nil {
		return fmt.Errorf("save poll: %w", err)
	}
	return nil
}

func (s *VoteService) voteChannel(ctx context.Context, guildID string) (string, error) {
	guild, err := s.store.Guild(ctx, guildID)
	if err != nil {
		return "", fmt.Errorf("load guild: %w", err)
	}
	if guild.VoteChannelID == "" {
		return "", errors.New("the channel for the vote is not set up")
	}
	return guild.VoteChannelID, nil
}

func messageIDs(polls []*database.MetricPoll) []string {
	var ids []string
	for _, p := range polls {
		if p.MessageID != "" {
			ids = append(ids, p.MessageID)
		}
	}
	return ids
}

// draftPoll picks and stores the options of a new poll. Its errors go to the
// admin log, so they must not name the Mystery Pick.
func (s *VoteService) draftPoll(ctx context.Context, current *database.Event, closesAt time.Time) (*database.MetricPoll, error) {
	channelID, err := s.voteChannel(ctx, current.GuildID)
	if err != nil {
		return nil, err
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
		ChannelID:       channelID,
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
	what := "boss"
	if eventType == database.EventTypeSOTW {
		what = "skill"
	}
	return fmt.Sprintf("Which %s for week %d?", what, WeekOf(weekStart).Number())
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
	defer func() {
		// During a week change, which waits for the results, nothing may wait
		// for a message to the admins.
		if wait == 0 {
			s.reportLatePolls(ctx, now, due)
		}
	}()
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

func (s *VoteService) reportLatePolls(ctx context.Context, now time.Time, unresolved []*database.MetricPoll) {
	for _, p := range unresolved {
		if now.Sub(p.ClosesAt) >= pollResultLate {
			s.problems.Report(ctx, p.GuildID, readProblem(p), fmt.Sprintf("⚠️ The votes for the %s could not be read: %s. The bot keeps trying.", weekName(p.Type), s.logged[closeKey(p)]))
		}
	}
}

func readProblem(p *database.MetricPoll) string { return fmt.Sprintf("poll-read/%d", p.ID) }

func closeKey(p *database.MetricPoll) string { return fmt.Sprintf("close/%d", p.ID) }

// RemoveUsedPolls deletes the polls whose week change is done from Discord,
// with the messages about their results. While the channel for the vote still has
// to be hidden they stay, up to usedPollWait. The votes stay stored.
func (s *VoteService) RemoveUsedPolls(ctx context.Context, now time.Time) {
	polls, err := s.store.MetricPollsToRemove(ctx)
	if err != nil {
		log.Printf("Failed to load the polls to remove: %v", err)
		return
	}
	for _, p := range polls {
		if ctx.Err() != nil {
			return
		}
		used, err := s.isUsed(ctx, p)
		if err != nil {
			log.Printf("[Guild %s] Failed to check the %s poll: %v", p.GuildID, p.Type, err)
			continue
		}
		if used && !s.mustStay(ctx, now, p) {
			s.removePoll(ctx, now, p)
		}
	}
}

// mustStay reports whether members would see the channel for the vote without the
// used poll p.
func (s *VoteService) mustStay(ctx context.Context, now time.Time, p *database.MetricPoll) bool {
	if p.MessageID == "" || now.Sub(p.ClosesAt) >= usedPollWait {
		return false
	}
	guild, err := s.store.Guild(ctx, p.GuildID)
	if err != nil {
		log.Printf("[Guild %s] Failed to load the channel for the vote: %v", p.GuildID, err)
		return true
	}
	if p.ChannelID != guild.VoteChannelID || p.ChannelID == guild.LogChannelID {
		return false // the bot does not hide this channel
	}
	visible, err := s.board.IsVisible(ctx, p.ChannelID)
	return err != nil || visible
}

func (s *VoteService) removePoll(ctx context.Context, now time.Time, p *database.MetricPoll) {
	name := weekName(p.Type)
	if p.Status == database.MetricPollFailed && p.MessageID == "" {
		forced, err := forcedFor(ctx, s.store, p.GuildID, p.Type, p.ClosesAt)
		if err != nil {
			log.Printf("[Guild %s] Failed to check the %s poll: %v", p.GuildID, p.Type, err)
			return
		}
		if forced != nil {
			_ = s.dropDraft(ctx, p)
			return
		}
	}
	if p.Status == database.MetricPollFailed {
		s.problems.Report(ctx, p.GuildID, readProblem(p), fmt.Sprintf("⚠️ The poll for the %s is gone, so its votes do not count.", name))
	} else {
		s.problems.Solve(ctx, p.GuildID, readProblem(p), fmt.Sprintf("✅ The votes for the %s are read now", name))
	}
	if p.MessageID != "" {
		resultRemoved, err := s.board.RemovePoll(ctx, p.ChannelID, p.MessageID)
		waitedLongEnough := now.Sub(p.ClosesAt) >= pollResultMessageWait
		switch {
		case errors.Is(err, ErrPollRemovalRefused), err != nil && waitedLongEnough:
			s.problems.Report(ctx, p.GuildID, fmt.Sprintf("poll-remove/%d", p.ID), fmt.Sprintf("⚠️ The old poll for the %s or the message about its result could not be deleted: %v. Delete it by hand.", name, err))
		case err != nil:
			return
		case !resultRemoved && !waitedLongEnough:
			return // Discord may still post it
		}
	}
	p.MessageRemoved = true
	if err := s.store.UpdateMetricPoll(ctx, p); err != nil {
		log.Printf("[Guild %s] Failed to save the %s poll: %v", p.GuildID, p.Type, err)
	}
}

// isUsed reports whether the week change that a poll was for is done.
func (s *VoteService) isUsed(ctx context.Context, p *database.MetricPoll) (bool, error) {
	if p.Status != database.MetricPollClosed && p.Status != database.MetricPollFailed {
		return false, nil
	}
	current, err := s.store.ActiveEvent(ctx, p.GuildID, p.Type)
	if errors.Is(err, database.ErrNoActiveEvent) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("load this week's event: %w", err)
	}
	return !p.ClosesAt.After(current.StartTime), nil
}

// UnusedPollChannels returns the channels of the polls that are open or whose
// result is not used yet.
func (s *VoteService) UnusedPollChannels(ctx context.Context, guildID string) ([]string, error) {
	var channelIDs []string
	for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
		polls, err := s.store.MetricPolls(ctx, guildID, eventType)
		if err != nil {
			return nil, fmt.Errorf("load polls: %w", err)
		}
		for _, p := range polls {
			used, err := s.isUsed(ctx, p)
			if err != nil {
				return nil, err
			}
			if !used {
				channelIDs = append(channelIDs, p.ChannelID)
			}
		}
	}
	return channelIDs, nil
}

// OpenPollChannels returns the channels of the polls that take votes now.
func (s *VoteService) OpenPollChannels(ctx context.Context, guildID string) ([]string, error) {
	var channelIDs []string
	for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
		poll, err := s.openPollOf(ctx, guildID, eventType)
		if err != nil {
			return nil, err
		}
		if poll != nil {
			channelIDs = append(channelIDs, poll.ChannelID)
		}
	}
	return channelIDs, nil
}

// openPollOf returns the poll of a type that takes votes now, or nil.
func (s *VoteService) openPollOf(ctx context.Context, guildID string, eventType database.EventType) (*database.MetricPoll, error) {
	polls, err := s.store.MetricPolls(ctx, guildID, eventType)
	if err != nil {
		return nil, fmt.Errorf("load polls: %w", err)
	}
	now := clock.Now()
	for _, p := range polls {
		if p.Status == database.MetricPollOpen && p.ClosesAt.After(now) {
			return p, nil
		}
	}
	return nil, nil
}

// closePoll tries to end the poll and store its votes. It reports whether the
// poll is resolved: its votes are stored, or it is marked as failed.
func (s *VoteService) closePoll(ctx context.Context, now time.Time, p *database.MetricPoll) bool {
	key := closeKey(p)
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
		polls, err := s.store.MetricPolls(ctx, p.GuildID, p.Type)
		if err != nil {
			return fmt.Errorf("load polls: %w", err)
		}
		messageID, err := s.board.FindPoll(ctx, p.ChannelID, pollQuestion(p.Type, p.ClosesAt), messageIDs(polls))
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
// replaces an earlier forced pick, and reports whether members can vote already.
// It returns ErrMetricNotInPool if name is not in the current pool.
func (s *VoteService) ForceNext(ctx context.Context, guildID string, eventType database.EventType, name string) (forced *database.ForcedMetric, voteOpen bool, err error) {
	current, err := s.store.ActiveEvent(ctx, guildID, eventType)
	if errors.Is(err, database.ErrNoActiveEvent) {
		return nil, false, usererr.Error("no week runs, so there is no next one to choose for")
	}
	if err != nil {
		return nil, false, fmt.Errorf("load this week's event: %w", err)
	}
	pool, err := s.MetricNames(ctx, eventType)
	if err != nil {
		return nil, false, err
	}
	i := slices.IndexFunc(pool, func(n string) bool { return strings.EqualFold(n, strings.TrimSpace(name)) })
	if i < 0 {
		return nil, false, fmt.Errorf("%w: %w", ErrMetricNotInPool, usererr.New("%s is not in the list of %s", name, metricPool(eventType)))
	}
	forced = &database.ForcedMetric{GuildID: guildID, Type: eventType, WeekStart: current.EndTime, MetricJSONID: pool[i]}
	if err := s.store.SaveForcedMetric(ctx, forced); err != nil {
		return nil, false, fmt.Errorf("save forced pick: %w", err)
	}
	poll, err := s.openPollOf(ctx, guildID, eventType)
	if err != nil {
		log.Printf("[Guild %s] Failed to look for an open %s poll: %v", guildID, eventType, err)
	}
	return forced, poll != nil, nil
}

type forcedMetrics interface {
	ForcedMetric(ctx context.Context, guildID string, eventType database.EventType) (*database.ForcedMetric, error)
}

// forcedFor returns what an admin picked for the week that starts at weekStart,
// or nil. A week of the old /start can begin some seconds after 00:00.
func forcedFor(ctx context.Context, store forcedMetrics, guildID string, eventType database.EventType, weekStart time.Time) (*database.ForcedMetric, error) {
	forced, err := store.ForcedMetric(ctx, guildID, eventType)
	if errors.Is(err, database.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load forced pick: %w", err)
	}
	if !weekStartOf(forced.WeekStart).Equal(weekStartOf(weekStart)) {
		return nil, nil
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
	forced, err := forcedFor(ctx, s.store, ending.GuildID, ending.Type, ending.EndTime)
	if err != nil {
		return nil, nil, err
	}
	if forced != nil {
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
		notes = append(notes, "No poll was posted")
	case polls[i].Status == database.MetricPollClosed:
		choices = append(choices, pollWinner(polls[i]))
	case polls[i].Status == database.MetricPollOpen:
		notes = append(notes, "The votes could not be read in time")
	default:
		notes = append(notes, "The poll is gone, so its votes do not count")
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

// weekName is what readers call an event of a type.
func weekName(eventType database.EventType) string {
	if eventType == database.EventTypeBOTW {
		return "Boss of the Week"
	}
	return "Skill of the Week"
}

// metricPool is what readers call the pool for a type.
func metricPool(eventType database.EventType) string {
	if eventType == database.EventTypeBOTW {
		return "bosses"
	}
	return "skills"
}

func metricKind(eventType database.EventType) string {
	if eventType == database.EventTypeBOTW {
		return "boss"
	}
	return "skill"
}
