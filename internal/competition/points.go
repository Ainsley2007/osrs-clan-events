package competition

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/ranks"
)

// The points table. Top 3 points come on top of the minimum.
var (
	weekPrizes = map[database.EventType]weekPrize{
		database.EventTypeBOTW: {
			minimumSource: database.PointSourceBOTWMinimum, minimum: 5000,
			top3Source: database.PointSourceBOTWTop3, top3: [3]int{3000, 2000, 1000},
		},
		database.EventTypeSOTW: {
			minimumSource: database.PointSourceSOTWMinimum, minimum: 2000,
			top3Source: database.PointSourceSOTWTop3, top3: [3]int{1500, 1000, 500},
		},
	}
	quarterTop3 = [3]int{30000, 20000, 10000}
)

// QuarterPrizes returns the points for the top 3 of a quarter.
func QuarterPrizes() [3]int { return quarterTop3 }

// quarterMinWeeks is how many weeks a member must have joined for a quarter bonus.
const quarterMinWeeks = 4

type weekPrize struct {
	minimumSource, top3Source database.PointSource
	minimum                   int
	top3                      [3]int
}

// PointsStore is the minimal persistence interface for points.
type PointsStore interface {
	SnapshotsWithAccounts(ctx context.Context, eventID int64) ([]*database.SnapshotWithAccount, error)
	ActiveEvents(ctx context.Context, guildID string, eventType database.EventType) ([]*database.Event, error)
	TotalPoints(ctx context.Context, guildID, discordUserID string) (int, error)
	MemberRank(ctx context.Context, guildID, discordUserID string) (*database.MemberRank, error)
	SaveCorrection(ctx context.Context, p *database.PointPayout, rankOf func(points int) int) (rankChanged bool, err error)
	SavePointPayoutsOnce(ctx context.Context, guildID string, source database.PointSource, onceKey string, payouts []*database.PointPayout) (bool, error)
	HasPointPayout(ctx context.Context, guildID string, source database.PointSource, onceKey string) (bool, error)
	SettleQuarter(ctx context.Context, guildID, quarter string, bonuses []*database.PointPayout, settledAt time.Time) (bool, error)
	UnsettledQuarters(ctx context.Context) ([]database.GuildQuarter, error)
	QuarterScores(ctx context.Context, guildID, quarter string) ([]database.QuarterScore, error)
	QuarterBonuses(ctx context.Context, guildID, quarter string) ([]database.QuarterBonus, error)
	PaidMembers(ctx context.Context, guildID string, source database.PointSource, onceKey string) (int, error)
}

// PointsService pays points when a week or a quarter ends. Proofs pay without it,
// see ProofAward.
type PointsService struct {
	store PointsStore
	start time.Time
}

// NewPointsService returns a PointsService. The week that starts at start is
// the first one that pays for the boss and the skill; with a zero start none does.
func NewPointsService(store PointsStore, start time.Time) *PointsService {
	return &PointsService{store: store, start: start}
}

// Start returns when the first week that pays starts, or the zero time if that
// is not decided yet.
func (s *PointsService) Start() time.Time { return s.start }

// Pays reports whether the boss and the skill of the given week pay points.
func (s *PointsService) Pays(week Week) bool {
	return !s.start.IsZero() && !week.Start.Before(s.start)
}

// WeekStatus tells whether an event pays points.
type WeekStatus int

// Week statuses.
const (
	WeekPays        WeekStatus = iota
	WeekBeforeStart            // the event's week starts before the points do
	WeekAlreadyPaid            // an earlier event of this type paid this week
)

// WeekResult is how the members do in an event.
type WeekResult struct {
	Status        WeekStatus
	Minimum       int64  // kills or XP
	MinimumPoints int    // for reaching the minimum; 0 if the event does not pay
	Top3Points    [3]int // on top of that; 0 if the event does not pay
	Reached       []WeekStanding
	OnTheWay      []WeekStanding // gained something but not the minimum, closest first
}

// WeekStanding is a member who gained something in an event. Members below the
// minimum have no place.
type WeekStanding struct {
	DiscordUserID string
	Accounts      []AccountGain
	Gain          int64 // over all accounts
	Place         int
	minimum, top3 int // points; 0 if the event does not pay
}

// AccountGain is one account's share of a member's gain.
type AccountGain struct {
	RSN  string
	Gain int64
}

// WeekResult returns how the members do in an event, highest gain first.
func (s *PointsService) WeekResult(ctx context.Context, event *database.Event) (WeekResult, error) {
	prize, ok := weekPrizes[event.Type]
	if !ok {
		return WeekResult{}, fmt.Errorf("invalid event type: %s", event.Type)
	}
	result := WeekResult{Status: WeekPays, Minimum: minimumOf(event)}
	week := WeekOf(event.StartTime)
	if !s.Pays(week) {
		result.Status = WeekBeforeStart
	} else {
		paid, err := s.store.HasPointPayout(ctx, event.GuildID, prize.minimumSource, weekKey(week.Start))
		if err != nil {
			return WeekResult{}, fmt.Errorf("check earlier payouts: %w", err)
		}
		if paid {
			result.Status = WeekAlreadyPaid
		}
	}

	snapshots, err := s.store.SnapshotsWithAccounts(ctx, event.ID)
	if err != nil {
		return WeekResult{}, fmt.Errorf("get snapshots with accounts: %w", err)
	}
	result.Reached, result.OnTheWay = rankWeek(result.Minimum, snapshots)
	if result.Status == WeekPays {
		result.MinimumPoints, result.Top3Points = prize.minimum, prize.top3
		for i := range result.Reached {
			result.Reached[i].minimum = prize.minimum
			result.Reached[i].top3 = top3Points(prize.top3, result.Reached[i].Place)
		}
	}
	return result, nil
}

func minimumOf(event *database.Event) int64 {
	if event.Type == database.EventTypeBOTW {
		return int64(event.ThresholdKC)
	}
	return int64(event.XPThreshold)
}

// rankWeek splits the members who gained something into those who reached the
// minimum and those who did not.
func rankWeek(minimum int64, snapshots []*database.SnapshotWithAccount) (reached, onTheWay []WeekStanding) {
	members := make(map[string]*WeekStanding)
	for _, swa := range snapshots {
		id := swa.Account.DiscordUserID
		if members[id] == nil {
			members[id] = &WeekStanding{DiscordUserID: id}
		}
		gain := max(swa.Snapshot.CurrentValue-swa.Snapshot.StartValue, 0)
		members[id].Accounts = append(members[id].Accounts, AccountGain{swa.Account.RSN, gain})
		members[id].Gain += gain
	}

	var standings []WeekStanding
	for _, member := range members {
		if member.Gain > 0 {
			standings = append(standings, *member)
		}
	}
	slices.SortFunc(standings, func(a, b WeekStanding) int {
		return cmp.Or(cmp.Compare(b.Gain, a.Gain), cmp.Compare(a.DiscordUserID, b.DiscordUserID))
	})
	below := slices.IndexFunc(standings, func(m WeekStanding) bool { return m.Gain < minimum })
	if below < 0 {
		below = len(standings)
	}
	reached, onTheWay = standings[:below], standings[below:]
	for i := range reached {
		reached[i].Place = i + 1
		if i > 0 && reached[i].Gain == reached[i-1].Gain {
			reached[i].Place = reached[i-1].Place
		}
	}
	return reached, onTheWay
}

func top3Points(top3 [3]int, place int) int {
	if place > len(top3) {
		return 0
	}
	return top3[place-1]
}

// weekKey names a week in point_payouts.once_key.
func weekKey(weekStart time.Time) string { return weekStart.Format(time.DateOnly) }

// WeekPayout is the result of PayWeek.
type WeekPayout struct {
	Status  WeekStatus
	Members int       // how many got points
	Start   time.Time // when the first week that pays starts; zero if not decided
}

// String tells in plain words who got points, or why nobody did.
func (p WeekPayout) String() string {
	switch {
	case p.Status == WeekBeforeStart && p.Start.IsZero():
		return "no points, because points for the boss and the skill have not started yet"
	case p.Status == WeekBeforeStart:
		return "no points, because points for the boss and the skill start on " + p.Start.Format("Monday 2 January 2006")
	case p.Status == WeekAlreadyPaid:
		return "no points, because the points of this week were already paid"
	case p.Members == 0:
		return "no points, because nobody reached the minimum"
	case p.Members == 1:
		return "1 member got points"
	}
	return fmt.Sprintf("%d members got points", p.Members)
}

// PayWeek pays the points of an event that ends. Calling it again for the same
// week and event type pays nothing.
func (s *PointsService) PayWeek(ctx context.Context, event *database.Event) (WeekPayout, error) {
	standings, err := s.WeekResult(ctx, event)
	if err != nil {
		return WeekPayout{}, err
	}
	result := WeekPayout{Status: standings.Status, Start: s.start}
	if result.Status != WeekPays {
		return result, nil
	}
	prize := weekPrizes[event.Type]
	weekStart := weekStartOf(event.StartTime)
	var payouts []*database.PointPayout
	for _, member := range standings.Reached {
		payout := database.PointPayout{
			GuildID:       event.GuildID,
			DiscordUserID: member.DiscordUserID,
			Source:        prize.minimumSource,
			Amount:        member.minimum,
			Quarter:       QuarterOf(weekStart).String(),
			OnceKey:       weekKey(weekStart),
			Reason:        event.MetricJSONID + ": reached the minimum",
			PaidAt:        clock.Now(),
		}
		payouts = append(payouts, &payout)
		if member.top3 > 0 {
			top3 := payout
			top3.Source, top3.Amount = prize.top3Source, member.top3
			top3.Reason = fmt.Sprintf("%s: place %d", event.MetricJSONID, member.Place)
			payouts = append(payouts, &top3)
		}
	}
	saved, err := s.store.SavePointPayoutsOnce(ctx, event.GuildID, prize.minimumSource, weekKey(weekStart), payouts)
	if err != nil {
		return WeekPayout{}, fmt.Errorf("save payouts: %w", err)
	}
	if saved {
		result.Members = len(standings.Reached)
	} else {
		result.Status = WeekAlreadyPaid
	}
	log.Printf("[Guild %s] %s week of %s: %s", event.GuildID, event.Type, weekKey(weekStart), result)
	return result, nil
}

// PaidWeek returns the payout of an event that PayWeek handled before.
func (s *PointsService) PaidWeek(ctx context.Context, event *database.Event) (WeekPayout, error) {
	week := WeekOf(event.StartTime)
	if !s.Pays(week) {
		return WeekPayout{Status: WeekBeforeStart, Start: s.start}, nil
	}
	members, err := s.store.PaidMembers(ctx, event.GuildID, weekPrizes[event.Type].minimumSource, weekKey(week.Start))
	return WeekPayout{Members: members, Start: s.start}, err
}

// SettleQuarters pays the bonuses of every quarter that is over and has no
// running events left. It returns the guilds with a newly settled quarter.
func (s *PointsService) SettleQuarters(ctx context.Context) ([]string, error) {
	return s.settleQuarters(ctx, func(string) bool { return true })
}

// SettleQuartersOf is like SettleQuarters for one guild.
func (s *PointsService) SettleQuartersOf(ctx context.Context, guildID string) error {
	_, err := s.settleQuarters(ctx, func(id string) bool { return id == guildID })
	return err
}

func (s *PointsService) settleQuarters(ctx context.Context, isWanted func(guildID string) bool) ([]string, error) {
	unsettled, err := s.store.UnsettledQuarters(ctx)
	if err != nil {
		return nil, fmt.Errorf("load unsettled quarters: %w", err)
	}
	var guildIDs []string
	var errs []error
	for _, q := range unsettled {
		if !isWanted(q.GuildID) {
			continue
		}
		settled, err := s.settleQuarter(ctx, q.GuildID, q.Quarter)
		if err != nil {
			errs = append(errs, fmt.Errorf("guild %s, %s: %w", q.GuildID, q.Quarter, err))
		}
		if settled && !slices.Contains(guildIDs, q.GuildID) {
			guildIDs = append(guildIDs, q.GuildID)
		}
	}
	return guildIDs, errors.Join(errs...)
}

func (s *PointsService) settleQuarter(ctx context.Context, guildID, name string) (bool, error) {
	quarter, err := ParseQuarter(name)
	if err != nil {
		return false, err
	}
	now := clock.Now()
	if now.Before(quarter.End()) {
		return false, nil
	}
	for eventType := range weekPrizes {
		events, err := s.store.ActiveEvents(ctx, guildID, eventType)
		if err != nil {
			return false, fmt.Errorf("load running events: %w", err)
		}
		if slices.ContainsFunc(events, func(e *database.Event) bool { return e.StartTime.Before(quarter.End()) }) {
			return false, nil
		}
	}

	scores, err := s.store.QuarterScores(ctx, guildID, name)
	if err != nil {
		return false, fmt.Errorf("load scores: %w", err)
	}
	scores = slices.DeleteFunc(scores, func(score database.QuarterScore) bool { return score.JoinedWeeks < quarterMinWeeks })
	var bonuses []*database.PointPayout
	for _, member := range rankQuarter(scores) {
		amount := top3Points(quarterTop3, member.Place)
		if amount == 0 {
			break
		}
		bonuses = append(bonuses, &database.PointPayout{
			GuildID:       guildID,
			DiscordUserID: member.DiscordUserID,
			Source:        database.PointSourceQuarterTop3,
			Amount:        amount,
			Quarter:       name,
			OnceKey:       name,
			Reason:        fmt.Sprintf("Quarter %d: place %d", quarter.Number, member.Place),
			PaidAt:        now,
		})
	}
	settled, err := s.store.SettleQuarter(ctx, guildID, name, bonuses, now)
	if err != nil {
		return false, fmt.Errorf("save bonuses: %w", err)
	}
	if settled {
		log.Printf("[Guild %s] Settled %s: %d quarter bonuses paid", guildID, name, len(bonuses))
	}
	return settled, nil
}

// QuarterStanding is a member's place on the leaderboard of a quarter.
type QuarterStanding struct {
	DiscordUserID string
	Points        int
	Place         int
}

// QuarterStandings returns the leaderboard of a quarter: everyone with points.
func (s *PointsService) QuarterStandings(ctx context.Context, guildID string, quarter Quarter) ([]QuarterStanding, error) {
	scores, err := s.store.QuarterScores(ctx, guildID, quarter.String())
	if err != nil {
		return nil, fmt.Errorf("load scores: %w", err)
	}
	// An admin correction can bring a score below zero.
	scores = slices.DeleteFunc(scores, func(score database.QuarterScore) bool { return score.Points <= 0 })
	return rankQuarter(scores), nil
}

// MemberStanding is where a member stands.
type MemberStanding struct {
	Rank    int             // the number of the rank
	Points  int             // over all quarters
	Quarter QuarterStanding // Place is 0 for a member without points in the quarter
}

// MemberStanding returns where a member stands. Someone without points has the
// first rank.
func (s *PointsService) MemberStanding(ctx context.Context, guildID, discordUserID string, quarter Quarter) (MemberStanding, error) {
	points, err := s.store.TotalPoints(ctx, guildID, discordUserID)
	if err != nil {
		return MemberStanding{}, fmt.Errorf("load total points: %w", err)
	}
	standing := MemberStanding{Rank: ranks.For(points), Points: points}
	saved, err := s.store.MemberRank(ctx, guildID, discordUserID)
	if err != nil && !errors.Is(err, database.ErrNotFound) {
		return MemberStanding{}, fmt.Errorf("load rank: %w", err)
	}
	if err == nil {
		standing.Rank = max(standing.Rank, saved.Rank)
	}
	members, err := s.QuarterStandings(ctx, guildID, quarter)
	if err != nil {
		return MemberStanding{}, err
	}
	if i := slices.IndexFunc(members, func(m QuarterStanding) bool { return m.DiscordUserID == discordUserID }); i >= 0 {
		standing.Quarter = members[i]
	}
	return standing, nil
}

// MemberWeek is how a member does in an event that runs.
type MemberWeek struct {
	Event *database.Event
	Goal  int64 // kills or XP
	Gain  int64 // over all accounts
	Place int   // 0 below the goal
}

// MemberWeeks returns how a member does in the boss and the skill that run.
func (s *PointsService) MemberWeeks(ctx context.Context, guildID, discordUserID string) ([]MemberWeek, error) {
	var weeks []MemberWeek
	for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
		events, err := s.store.ActiveEvents(ctx, guildID, eventType)
		if err != nil {
			return nil, fmt.Errorf("load running events: %w", err)
		}
		if len(events) == 0 {
			continue
		}
		result, err := s.WeekResult(ctx, events[0])
		if err != nil {
			return nil, err
		}
		week := MemberWeek{Event: events[0], Goal: result.Minimum}
		members := slices.Concat(result.Reached, result.OnTheWay)
		if i := slices.IndexFunc(members, func(m WeekStanding) bool { return m.DiscordUserID == discordUserID }); i >= 0 {
			week.Gain, week.Place = members[i].Gain, members[i].Place
		}
		weeks = append(weeks, week)
	}
	return weeks, nil
}

// QuarterWinner is a member who got a bonus for a quarter.
type QuarterWinner struct {
	DiscordUserID string
	Points        int // without the bonus
	Bonus         int
	Place         int
}

// QuarterWinners returns the members who got a bonus for a quarter, the first
// place first; nobody as long as the bonuses are not paid.
func (s *PointsService) QuarterWinners(ctx context.Context, guildID string, quarter Quarter) ([]QuarterWinner, error) {
	bonuses, err := s.store.QuarterBonuses(ctx, guildID, quarter.String())
	if err != nil {
		return nil, fmt.Errorf("load bonuses: %w", err)
	}
	winners := make([]QuarterWinner, len(bonuses))
	for i, b := range bonuses {
		winners[i] = QuarterWinner{b.DiscordUserID, b.Points, b.Bonus, i + 1}
		if i > 0 && b.Bonus == bonuses[i-1].Bonus {
			winners[i].Place = winners[i-1].Place
		}
	}
	return winners, nil
}

// rankQuarter gives places to scores, which are sorted from high to low.
func rankQuarter(scores []database.QuarterScore) []QuarterStanding {
	standings := make([]QuarterStanding, len(scores))
	for i, score := range scores {
		standings[i] = QuarterStanding{score.DiscordUserID, score.Points, i + 1}
		if i > 0 && score.Points == scores[i-1].Points {
			standings[i].Place = standings[i-1].Place
		}
	}
	return standings
}

// AddCorrection adds points to a member who has a first rank, or subtracts them
// if amount is negative, and changes the rank if needed.
func (s *PointsService) AddCorrection(ctx context.Context, guildID, discordUserID, adminID string, amount int) (rankChanged bool, err error) {
	now := clock.Now()
	return s.store.SaveCorrection(ctx, &database.PointPayout{
		GuildID:       guildID,
		DiscordUserID: discordUserID,
		Source:        database.PointSourceCorrection,
		Amount:        amount,
		Quarter:       QuarterOf(now).String(),
		Reason:        "correction by admin " + adminID,
		PaidAt:        now,
	}, ranks.For)
}
