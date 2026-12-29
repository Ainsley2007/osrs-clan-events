package competition

import (
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/ranks"
)

var pbTop3 = [3]int{3000, 2000, 1000}

// ProofQuarterLimit is the most points that a member gets for PBs and drop
// splits together in a quarter.
const ProofQuarterLimit = 25_000

// PBPoints returns the points per member for a PB on a place of the board, where
// 0 is no place.
func PBPoints(place int) int {
	if place < 1 {
		return 0
	}
	return top3Points(pbTop3, place)
}

// SplitMinimum is the lowest total value of a drop split that pays points.
const SplitMinimum = 1_000_000

var splitPoints = []struct {
	from   int64 // total value
	points int
}{
	{1_000_000_000, 5000}, {200_000_000, 3500}, {50_000_000, 2000}, {10_000_000, 1000}, {SplitMinimum, 500},
}

// SplitPoints returns the points per member for a drop split of a total value.
func SplitPoints(value int64) int {
	for _, row := range splitPoints {
		if value >= row.from {
			return row.points
		}
	}
	return 0
}

// PaysProofFrom reports whether a proof that was sent in at a time pays points.
func (s *PointsService) PaysProofFrom(sentAt time.Time) bool {
	return !s.start.IsZero() && !sentAt.Before(s.start)
}

// ProofAward completes the award of a proof that an admin approves now.
func (s *PointsService) ProofAward(award database.Award) *database.Award {
	now := clock.Now()
	award.PaidAt = now
	award.Quarter = WeekOf(now).Quarter().String()
	award.QuarterLimit = ProofQuarterLimit
	award.RankOf = ranks.For
	return &award
}

// PaysProofs reports whether PBs and drop splits that are sent in now pay points.
func (s *PointsService) PaysProofs() bool { return s.PaysProofFrom(clock.Now()) }
