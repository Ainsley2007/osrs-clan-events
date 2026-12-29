package competition

import "testing"

func TestPBPoints(t *testing.T) {
	for place, want := range map[int]int{0: 0, 1: 3000, 2: 2000, 3: 1000, 4: 0} {
		if got := PBPoints(place); got != want {
			t.Errorf("PBPoints(%d) = %d, want %d", place, got, want)
		}
	}
}

func TestSplitPoints(t *testing.T) {
	for value, want := range map[int64]int{
		0: 0, 999_999: 0,
		1_000_000: 500, 9_999_999: 500,
		10_000_000: 1000, 49_999_999: 1000,
		50_000_000: 2000, 199_999_999: 2000,
		200_000_000: 3500, 999_999_999: 3500,
		1_000_000_000: 5000, 10_000_000_000: 5000,
	} {
		if got := SplitPoints(value); got != want {
			t.Errorf("SplitPoints(%d) = %d, want %d", value, got, want)
		}
	}
}
