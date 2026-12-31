package pb

import (
	"sort"

	"osrs-events/internal/database"
)

// PlacedRecord is a PB with its place on the board, from 1 to 3.
type PlacedRecord struct {
	Record *database.PBRecord
	Place  int
}

// RankBoard returns the PBs of a category that are on the board. The same time
// shares a place, and the next time gets the next place.
func RankBoard(records []*database.PBRecord) []PlacedRecord {
	if len(records) == 0 {
		return nil
	}

	sorted := append([]*database.PBRecord(nil), records...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].TimeCentiseconds != sorted[j].TimeCentiseconds {
			return sorted[i].TimeCentiseconds < sorted[j].TimeCentiseconds
		}
		return sorted[i].UpdatedAt.Before(sorted[j].UpdatedAt)
	})

	rows := make([]PlacedRecord, 0, len(sorted))
	place := 0
	var lastTime int64
	for _, record := range sorted {
		if record == nil {
			continue
		}
		if place == 0 || record.TimeCentiseconds != lastTime {
			place++
			if place > 3 {
				break
			}
			lastTime = record.TimeCentiseconds
		}
		rows = append(rows, PlacedRecord{Record: record, Place: place})
	}
	return rows
}

// placeOf returns the place of a time among the PBs of a category, counted as on
// the board but also below it.
func placeOf(records []*database.PBRecord, timeCentiseconds int64) int {
	faster := make(map[int64]bool)
	for _, record := range records {
		if record.TimeCentiseconds < timeCentiseconds {
			faster[record.TimeCentiseconds] = true
		}
	}
	return len(faster) + 1
}
