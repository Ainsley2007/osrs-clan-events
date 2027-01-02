package competition

import (
	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/ranks"
)

var pbTop3 = [3]int{3000, 2000, 1000}

// PBPoints returns the points per member for a PB on a place of the board, where
// 0 is no place.
func PBPoints(place int) int {
	if place < 1 {
		return 0
	}
	return top3Points(pbTop3, place)
}

// SplitMinimum is the lowest total value of a drop split that pays points.
const SplitMinimum = 10_000_000

var splitPoints = []struct {
	from   int64 // total value
	points int
}{
	{1_000_000_000, 5000}, {200_000_000, 3500}, {50_000_000, 2000}, {SplitMinimum, 1000},
}

// SplitPoints returns the points for a drop split of a total value.
func SplitPoints(value int64) int {
	for _, row := range splitPoints {
		if value >= row.from {
			return row.points
		}
	}
	return 0
}

// ProofAward completes the award of a proof that an admin approves now. It pays
// whether the points for the boss and the skill have started or not.
func ProofAward(award database.Award) *database.Award {
	now := clock.Now()
	award.PaidAt = now
	award.Quarter = WeekOf(now).Quarter().String()
	award.RankOf = ranks.For
	return &award
}
