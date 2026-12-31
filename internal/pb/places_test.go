package pb

import (
	"testing"

	"osrs-events/internal/database"
)

func TestPlaceOf(t *testing.T) {
	var records []*database.PBRecord
	for _, time := range []int64{300, 100, 200, 100, 500, 400} {
		records = append(records, &database.PBRecord{TimeCentiseconds: time})
	}
	for time, want := range map[int64]int{100: 1, 200: 2, 300: 3, 400: 4, 500: 5} {
		if got := placeOf(records, time); got != want {
			t.Errorf("placeOf(%d) = %d, want %d", time, got, want)
		}
	}
	for _, row := range RankBoard(records) {
		if got := placeOf(records, row.Record.TimeCentiseconds); got != row.Place {
			t.Errorf("placeOf(%d) = %d, but the board says %d", row.Record.TimeCentiseconds, got, row.Place)
		}
	}
}
