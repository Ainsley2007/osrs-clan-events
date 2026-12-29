package competition

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"slices"
	"strings"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/firebase"
	"osrs-events/internal/osrs"
)

// EventService starts and completes BOTW and SOTW events.
type EventService struct {
	store           EventStore
	snapshotService SnapshotManager
	points          WeekPayer
	configProvider  OSRSConfigProvider
}

// NewEventService returns an EventService.
func NewEventService(store EventStore, snapshotService SnapshotManager, points WeekPayer, configProvider OSRSConfigProvider) *EventService {
	return &EventService{
		store:           store,
		snapshotService: snapshotService,
		points:          points,
		configProvider:  configProvider,
	}
}

const recentEventsWeightWindow = 52 // 52 weeks in a year

// StartEventResult describes a newly started event.
type StartEventResult struct {
	Event          *database.Event
	MetricName     string
	SnapshotResult *InitialSnapshotResult
}

// StartBOTW picks a boss and starts a Boss of the Week event.
func (s *EventService) StartBOTW(ctx context.Context, guildID string, startTime time.Time) (*StartEventResult, error) {
	event, metricName, err := s.prepareBOTWEvent(ctx, guildID, startTime, "")
	if err != nil {
		return nil, err
	}
	return s.start(ctx, event, metricName, startTime)
}

// start saves a prepared event and takes its initial snapshots. If the
// snapshots fail, the event is deactivated again, so a failed start does not
// leave a running event behind.
func (s *EventService) start(ctx context.Context, event *database.Event, metricName string, startTime time.Time) (*StartEventResult, error) {
	if err := s.CreateEvent(ctx, event); err != nil {
		return nil, fmt.Errorf("create event: %w", err)
	}
	snapshotResult, err := s.createSnapshotsIfStarted(ctx, event, startTime, metricName)
	if err != nil {
		if abortErr := s.store.DeactivateEvent(ctx, event.ID); abortErr != nil {
			return nil, fmt.Errorf("%w (deactivating the new event also failed: %v)", err, abortErr)
		}
		return nil, err
	}
	return &StartEventResult{
		Event:          event,
		MetricName:     metricName,
		SnapshotResult: snapshotResult,
	}, nil
}

// ErrEventAlreadyRunning is returned when starting an event while one of
// the same type is still active in the guild.
var ErrEventAlreadyRunning = errors.New("event already running")

// ErrMetricNotInPool is returned for a boss or skill that is not in the
// Remote Config pool.
var ErrMetricNotInPool = errors.New("not in the pool")

// prepareBOTWEvent builds a BOTW event (not persisted). Caller must CreateEvent and then create initial snapshots.
// An empty bossName draws a random boss.
func (s *EventService) prepareBOTWEvent(ctx context.Context, guildID string, startTime time.Time, bossName string) (*database.Event, string, error) {
	isRunning, err := s.IsEventRunning(ctx, guildID, database.EventTypeBOTW)
	if err != nil {
		return nil, "", fmt.Errorf("check event status: %w", err)
	}
	if isRunning {
		if activeEvent, _ := s.ActiveEvent(ctx, guildID, database.EventTypeBOTW); activeEvent != nil {
			return nil, "", fmt.Errorf("botw ends %s: %w", activeEvent.EndTime.Format("2006-01-02 15:04"), ErrEventAlreadyRunning)
		}
		return nil, "", fmt.Errorf("botw: %w", ErrEventAlreadyRunning)
	}
	config, err := s.configProvider.FetchOSRSConfig(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("fetch OSRS config: %w", err)
	}
	if len(config.Bosses) == 0 {
		return nil, "", fmt.Errorf("no bosses configured")
	}
	weekNumber, err := s.NextWeekNumber(ctx, guildID, database.EventTypeBOTW)
	if err != nil {
		return nil, "", fmt.Errorf("get week number: %w", err)
	}
	var bossConfig *firebase.BossConfig
	if bossName != "" {
		i := slices.IndexFunc(config.Bosses, func(b firebase.BossConfig) bool { return strings.EqualFold(b.Name, bossName) })
		if i < 0 {
			return nil, "", fmt.Errorf("boss %s: %w", bossName, ErrMetricNotInPool)
		}
		bossConfig = &config.Bosses[i]
	} else {
		var recentBosses []string
		if events, err := s.store.AllEventsByGuildAndType(ctx, guildID, database.EventTypeBOTW); err == nil {
			recentBosses = lastMetricNames(events, recentEventsWeightWindow)
		}
		weights, totalWeight := metricPickWeights(config.Bosses, recentBosses, func(b firebase.BossConfig) string { return b.Name })
		var roll metricPickRoll
		bossConfig, roll = weightedPickFromWeights(config.Bosses, weights, totalWeight)
		s.logMetricSelection(guildID, database.EventTypeBOTW, bossConfig.Name, weekNumber, len(config.Bosses), weights, totalWeight, recentBosses, roll)
	}
	bossesToTrackJSON, err := json.Marshal(bossConfig.BossesToTrack)
	if err != nil {
		return nil, "", fmt.Errorf("marshal bosses to track: %w", err)
	}
	event := &database.Event{
		GuildID:       guildID,
		Type:          database.EventTypeBOTW,
		WeekNumber:    weekNumber,
		MetricJSONID:  bossConfig.Name,
		BossesToTrack: string(bossesToTrackJSON),
		StartTime:     startTime,
		PointsPerKC:   bossConfig.PointsPerKC,
		ThresholdKC:   bossConfig.ThresholdKC,
	}
	return event, bossConfig.Name, nil
}

// StartSOTW picks a skill and starts a Skill of the Week event.
func (s *EventService) StartSOTW(ctx context.Context, guildID string, startTime time.Time) (*StartEventResult, error) {
	event, metricName, err := s.prepareSOTWEvent(ctx, guildID, startTime, "")
	if err != nil {
		return nil, err
	}
	return s.start(ctx, event, metricName, startTime)
}

// prepareSOTWEvent builds a SOTW event (not persisted). Caller must CreateEvent and then create initial snapshots.
// An empty skillName draws a random skill.
func (s *EventService) prepareSOTWEvent(ctx context.Context, guildID string, startTime time.Time, skillName string) (*database.Event, string, error) {
	isRunning, err := s.IsEventRunning(ctx, guildID, database.EventTypeSOTW)
	if err != nil {
		return nil, "", fmt.Errorf("check event status: %w", err)
	}
	if isRunning {
		if activeEvent, _ := s.ActiveEvent(ctx, guildID, database.EventTypeSOTW); activeEvent != nil {
			return nil, "", fmt.Errorf("sotw ends %s: %w", activeEvent.EndTime.Format("2006-01-02 15:04"), ErrEventAlreadyRunning)
		}
		return nil, "", fmt.Errorf("sotw: %w", ErrEventAlreadyRunning)
	}
	config, err := s.configProvider.FetchOSRSConfig(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("fetch OSRS config: %w", err)
	}
	if len(config.Skills) == 0 {
		return nil, "", fmt.Errorf("no skills configured")
	}
	weekNumber, err := s.NextWeekNumber(ctx, guildID, database.EventTypeSOTW)
	if err != nil {
		return nil, "", fmt.Errorf("get week number: %w", err)
	}
	var skillConfig *firebase.SkillConfig
	if skillName != "" {
		i := slices.IndexFunc(config.Skills, func(sk firebase.SkillConfig) bool { return strings.EqualFold(sk.Name, skillName) })
		if i < 0 {
			return nil, "", fmt.Errorf("skill %s: %w", skillName, ErrMetricNotInPool)
		}
		skillConfig = &config.Skills[i]
	} else {
		var recentSkills []string
		if events, err := s.store.AllEventsByGuildAndType(ctx, guildID, database.EventTypeSOTW); err == nil {
			recentSkills = lastMetricNames(events, recentEventsWeightWindow)
		}
		weights, totalWeight := metricPickWeights(config.Skills, recentSkills, func(sk firebase.SkillConfig) string { return sk.Name })
		var roll metricPickRoll
		skillConfig, roll = weightedPickFromWeights(config.Skills, weights, totalWeight)
		s.logMetricSelection(guildID, database.EventTypeSOTW, skillConfig.Name, weekNumber, len(config.Skills), weights, totalWeight, recentSkills, roll)
	}
	event := &database.Event{
		GuildID:      guildID,
		Type:         database.EventTypeSOTW,
		WeekNumber:   weekNumber,
		MetricJSONID: skillConfig.Name,
		StartTime:    startTime,
		PointsPerXP:  skillConfig.PointsPerXP,
		XPThreshold:  skillConfig.XPThreshold,
	}
	return event, skillConfig.Name, nil
}

// createSnapshotsIfStarted creates initial snapshots when the event's start time is now or in the past.
// During rollover the new event starts at the old event's end time, so this fires immediately.
func (s *EventService) createSnapshotsIfStarted(ctx context.Context, event *database.Event, startTime time.Time, metricName string) (*InitialSnapshotResult, error) {
	if startTime.UTC().After(clock.Now()) {
		return nil, nil
	}
	result, err := s.snapshotService.CreateInitialSnapshotsWithResult(ctx, event.ID, event.GuildID, metricName)
	if err != nil {
		return nil, fmt.Errorf("create initial snapshots: %w", err)
	}
	return result, nil
}

// IsEventRunning reports whether the guild has an active event of the given type.
func (s *EventService) IsEventRunning(ctx context.Context, guildID string, eventType database.EventType) (bool, error) {
	event, err := s.store.ActiveEvent(ctx, guildID, eventType)
	if err != nil {
		if errors.Is(err, database.ErrNoActiveEvent) {
			return false, nil
		}
		return false, err
	}

	return clock.Now().Before(event.EndTime.UTC()), nil
}

// CreateEvent saves a new event. It ends at the next Sunday 00:00 UTC after
// its start, so an event started mid-week is shorter than 7 days.
func (s *EventService) CreateEvent(ctx context.Context, event *database.Event) error {
	event.EndTime = nextWeekStart(event.StartTime)
	event.IsActive = true
	return s.store.CreateEvent(ctx, event)
}

// ActiveEvent returns the guild's running event of the given type.
func (s *EventService) ActiveEvent(ctx context.Context, guildID string, eventType database.EventType) (*database.Event, error) {
	return s.store.ActiveEvent(ctx, guildID, eventType)
}

// ActiveEvents returns the guild's running events of the given type.
func (s *EventService) ActiveEvents(ctx context.Context, guildID string, eventType database.EventType) ([]*database.Event, error) {
	return s.store.ActiveEvents(ctx, guildID, eventType)
}

// NextWeekNumber returns one more than the highest week number used by the
// guild's events of the given type.
func (s *EventService) NextWeekNumber(ctx context.Context, guildID string, eventType database.EventType) (int, error) {
	events, err := s.store.AllEventsByGuildAndType(ctx, guildID, eventType)
	if err != nil {
		return 0, fmt.Errorf("list %s events: %w", eventType, err)
	}

	maxWeek := 0
	for _, event := range events {
		if event.WeekNumber > maxWeek {
			maxWeek = event.WeekNumber
		}
	}

	return maxWeek + 1, nil
}

// CompleteEvent takes final snapshots, awards points and ends the event.
func (s *EventService) CompleteEvent(ctx context.Context, event *database.Event) (WeekPayout, error) {
	_, err := s.snapshotService.UpdateSnapshotsForEvent(ctx, event)
	if err != nil {
		return WeekPayout{}, fmt.Errorf("update final snapshots: %w", err)
	}

	return s.CompleteEventWithoutSnapshotUpdate(ctx, event)
}

// CompleteEventWithoutSnapshotUpdate completes an event without updating snapshots (assumes they're already updated)
func (s *EventService) CompleteEventWithoutSnapshotUpdate(ctx context.Context, event *database.Event) (WeekPayout, error) {
	payout, err := s.points.PayWeek(ctx, event)
	if err != nil {
		return WeekPayout{}, fmt.Errorf("pay points: %w", err)
	}

	if err := s.store.DeactivateEvent(ctx, event.ID); err != nil {
		return WeekPayout{}, fmt.Errorf("deactivate event: %w", err)
	}

	return payout, nil
}

// AbortStartedEvent deactivates a freshly created event when a paired start fails.
// It does not award points or update snapshots.
func (s *EventService) AbortStartedEvent(ctx context.Context, event *database.Event) error {
	if event == nil {
		return nil
	}
	return s.store.DeactivateEvent(ctx, event.ID)
}

// PreparedRolloverEvent holds a validated but not-yet-persisted next-week event.
// Produced by PrepareRolloverEvent and consumed by CommitRolloverEvent.
type PreparedRolloverEvent struct {
	Event      *database.Event
	MetricName string
	PickNote   string // for admins: why the pick is not the voted or forced one
}

// PrepareRolloverEvent selects the next metric and builds the new event without persisting anything.
// The metric is the admin's forced pick, else the poll's result, else a random draw.
// It may be called while the old event is still active in the DB (rollover knows it is replacing it).
// Any config-fetch or metric-selection failure is surfaced here before any mutations occur.
func (s *EventService) PrepareRolloverEvent(ctx context.Context, guildID string, eventType database.EventType, startTime time.Time) (*PreparedRolloverEvent, error) {
	ending, err := s.store.ActiveEvent(ctx, guildID, eventType)
	if err != nil && !errors.Is(err, database.ErrNoActiveEvent) {
		return nil, fmt.Errorf("load ending %s event: %w", eventType, err)
	}
	var choices []weekChoice
	var notes []string
	if ending != nil {
		choices, notes, err = s.weekChoices(ctx, ending)
		if err != nil {
			return nil, err
		}
	}
	for _, choice := range append(choices, weekChoice{pickedBy: database.PickedByRandom}) {
		event, err := s.prepareChoice(ctx, guildID, eventType, startTime, choice, ending)
		if errors.Is(err, ErrMetricNotInPool) {
			notes = append(notes, fmt.Sprintf("%s was chosen but is no longer in the pool", choice.metric))
			continue
		}
		if err != nil {
			return nil, err
		}
		event.PickedBy = choice.pickedBy
		prepared := &PreparedRolloverEvent{Event: event, MetricName: event.MetricJSONID}
		if choice.pickedBy != database.PickedByAdmin {
			prepared.PickNote = strings.Join(notes, "; ")
		}
		return prepared, nil
	}
	return nil, fmt.Errorf("no %s could be picked", eventType)
}

// prepareChoice builds the event for one choice. This week's boss or skill can
// run again after it was removed from the pool: it keeps its current settings.
func (s *EventService) prepareChoice(ctx context.Context, guildID string, eventType database.EventType, startTime time.Time, choice weekChoice, ending *database.Event) (*database.Event, error) {
	prepare := s.prepareSOTWEvent
	if eventType == database.EventTypeBOTW {
		prepare = s.prepareBOTWEvent
	}
	event, _, err := prepare(ctx, guildID, startTime, choice.metric)
	if errors.Is(err, ErrMetricNotInPool) && choice.pickedBy == database.PickedByRepeat && strings.EqualFold(choice.metric, ending.MetricJSONID) {
		weekNumber, err := s.NextWeekNumber(ctx, guildID, eventType)
		if err != nil {
			return nil, fmt.Errorf("get week number: %w", err)
		}
		again := *ending
		again.ID = 0
		again.WeekNumber = weekNumber
		again.StartTime = startTime
		return &again, nil
	}
	return event, err
}

// CommitRolloverEvent persists a PreparedRolloverEvent and seeds its initial snapshots from
// pre-fetched stats so no extra hiscores API calls are needed.
func (s *EventService) CommitRolloverEvent(ctx context.Context, prepared *PreparedRolloverEvent, statsByAccountID map[int64]*osrs.PlayerStats) error {
	if err := s.CreateEvent(ctx, prepared.Event); err != nil {
		return fmt.Errorf("create event: %w", err)
	}
	if err := s.snapshotService.CreateInitialSnapshotsForEventsFromStats(ctx, []*database.Event{prepared.Event}, statsByAccountID); err != nil {
		return fmt.Errorf("create initial snapshots from cache: %w", err)
	}
	return nil
}

func lastMetricNames(events []*database.Event, n int) []string {
	if n <= 0 || len(events) == 0 {
		return nil
	}
	if len(events) < n {
		n = len(events)
	}
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		if m := events[i].MetricJSONID; m != "" {
			out = append(out, m)
		}
	}
	return out
}

func countOccurrences(names []string) map[string]int {
	counts := make(map[string]int)
	for _, n := range names {
		if n == "" {
			continue
		}
		counts[strings.ToLower(n)]++
	}
	return counts
}

type metricPickWeight struct {
	Name   string
	Count  int
	Weight float64
}

type metricPickRoll struct {
	Value      float64 // random value in [0, totalWeight); -1 when uniform fallback was used
	UniformIdx int     // index from rand.Intn when uniform fallback was used; -1 otherwise
	PickedIdx  int     // index into the candidate slice; -1 when not set
}

func weightedPickBoss(bosses []firebase.BossConfig, recentNames []string) (*firebase.BossConfig, metricPickRoll) {
	weights, totalWeight := metricPickWeights(bosses, recentNames, func(b firebase.BossConfig) string { return b.Name })
	return weightedPickFromWeights(bosses, weights, totalWeight)
}

func metricPickWeights[T any](items []T, recentNames []string, nameOf func(T) string) ([]metricPickWeight, float64) {
	counts := countOccurrences(recentNames)
	weights := make([]metricPickWeight, len(items))
	var totalWeight float64
	for i, item := range items {
		name := nameOf(item)
		count := counts[strings.ToLower(name)]
		w := 1.0 / float64(1+count)
		weights[i] = metricPickWeight{Name: name, Count: count, Weight: w}
		totalWeight += w
	}
	return weights, totalWeight
}

func weightedPickFromWeights[T any](items []T, weights []metricPickWeight, totalWeight float64) (*T, metricPickRoll) {
	if len(items) == 0 {
		return nil, metricPickRoll{}
	}
	if totalWeight <= 0 {
		i := rand.Intn(len(items))
		return &items[i], metricPickRoll{UniformIdx: i, PickedIdx: i}
	}
	roll := rand.Float64() * totalWeight
	r := roll
	for i, w := range weights {
		r -= w.Weight
		if r <= 0 {
			return &items[i], metricPickRoll{Value: roll, UniformIdx: -1, PickedIdx: i}
		}
	}
	last := len(items) - 1
	return &items[last], metricPickRoll{Value: roll, UniformIdx: -1, PickedIdx: last}
}

func (s *EventService) logMetricSelection(guildID string, eventType database.EventType, selected string, weekNumber, candidateCount int, weights []metricPickWeight, totalWeight float64, recentNames []string, roll metricPickRoll) {
	log.Printf("%s", formatMetricSelectionLog(guildID, eventType, selected, weekNumber, candidateCount, weights, totalWeight, recentNames, roll))
}

func formatMetricSelectionLog(guildID string, eventType database.EventType, selected string, weekNumber, candidateCount int, weights []metricPickWeight, totalWeight float64, recentNames []string, roll metricPickRoll) string {
	label := strings.ToUpper(string(eventType))
	var b strings.Builder

	fmt.Fprintf(&b, "[Guild %s] %s selection\n", guildID, label)
	fmt.Fprintf(&b, "  pool:    %d candidates | %d events in %d-week window\n",
		candidateCount, len(recentNames), recentEventsWeightWindow)

	counts := countOccurrences(recentNames)
	if len(counts) > 0 {
		b.WriteString("  recent:\n")
		for _, line := range formatSortedOccurrenceLines(counts) {
			fmt.Fprintf(&b, "    %s\n", line)
		}
	}

	fmt.Fprintf(&b, "  weights (total %.6f):\n", totalWeight)
	var low float64
	pickedIdx := roll.PickedIdx
	if roll.UniformIdx >= 0 {
		pickedIdx = roll.UniformIdx
	}
	for i, w := range weights {
		high := low + w.Weight
		marker := ""
		if i == pickedIdx {
			marker = "  <- picked"
		}
		fmt.Fprintf(&b, "    [%2d] %-24s recent=%d  weight=%8.6f  range=[%8.6f, %8.6f)%s\n",
			i, w.Name, w.Count, w.Weight, low, high, marker)
		low = high
	}

	fmt.Fprintf(&b, "  roll: %s (week %d)", formatMetricRoll(roll, totalWeight, weights, selected), weekNumber)
	return b.String()
}

func formatSortedOccurrenceLines(counts map[string]int) []string {
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	slices.Sort(names)
	lines := make([]string, len(names))
	for i, name := range names {
		lines[i] = fmt.Sprintf("%s ×%d", name, counts[name])
	}
	return lines
}

func formatMetricRoll(roll metricPickRoll, totalWeight float64, weights []metricPickWeight, selected string) string {
	if roll.UniformIdx >= 0 {
		return fmt.Sprintf("uniform index %d (zero total weight) -> %q", roll.UniformIdx, selected)
	}
	var low float64
	for i, w := range weights {
		high := low + w.Weight
		if i == roll.PickedIdx {
			return fmt.Sprintf("%.6f in [%.6f, %.6f) -> %q", roll.Value, low, high, selected)
		}
		low = high
	}
	return fmt.Sprintf("%.6f of %.6f -> %q", roll.Value, totalWeight, selected)
}
