package splits

import (
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"osrs-events/internal/competition"
)

// maxValue is far above any drop in the game, so more is a typing mistake.
const maxValue = 10_000_000_000

var (
	errUnclearValue = errors.New("the bot does not understand that value. Write the total value like `45m`, `1.2b` or `45,000,000`")

	shortValue  = regexp.MustCompile(`^([0-9]+)(?:[.,]([0-9]+))?\s*([kmb])$`)
	fullValue   = regexp.MustCompile(`^[0-9]+$`)
	groupsValue = regexp.MustCompile(`^[1-9][0-9]{0,2}(?:(?:,[0-9]{3})+|(?:\.[0-9]{3})+|(?: [0-9]{3})+)$`)
	unitDigits  = map[string]int{"k": 3, "m": 6, "b": 9}
)

// ParseValue reads the total value of a split, such as "45m", "1,2b" or
// "45.000.000". It refuses what can mean two things, and less than the minimum.
func ParseValue(text string) (int64, error) {
	value, ok := parseValue(strings.ToLower(strings.TrimSpace(text)))
	if !ok || value > maxValue {
		return 0, errUnclearValue
	}
	if value < competition.SplitMinimum {
		return 0, fmt.Errorf("a split starts at %s, and this is %s", FormatValue(competition.SplitMinimum), FormatValue(value))
	}
	return value, nil
}

func parseValue(text string) (int64, bool) {
	if groupsValue.MatchString(text) {
		return parseDigits(strings.NewReplacer(",", "", ".", "", " ", "").Replace(text))
	}
	if fullValue.MatchString(text) {
		value, ok := parseDigits(text)
		return value, ok && value >= 1000 // "45" is probably 45m
	}
	match := shortValue.FindStringSubmatch(text)
	if match == nil {
		return 0, false
	}
	whole, part, digits := match[1], match[2], unitDigits[match[3]]
	if len(part) > digits {
		return 0, false
	}
	if len(part) == 3 && len(whole) <= 3 && whole[0] != '0' {
		// "1.500m" is 1.5m or 1500m, but 1234b is too much to be meant.
		if thousands, ok := parseDigits(whole + part + strings.Repeat("0", digits)); ok && thousands <= maxValue {
			return 0, false
		}
	}
	return parseDigits(whole + part + strings.Repeat("0", digits-len(part)))
}

func parseDigits(digits string) (int64, bool) {
	value, ok := new(big.Int).SetString(digits, 10)
	if !ok || !value.IsInt64() {
		return 0, false
	}
	return value.Int64(), true
}

// FormatValue writes a value short, such as 1,650,000,000 as "1.65B". It rounds
// down, so that a value never looks like the next row of the points table.
func FormatValue(value int64) string {
	for _, unit := range []struct {
		size int64
		name string
	}{{1_000_000_000, "B"}, {1_000_000, "M"}, {1_000, "K"}} {
		if value >= unit.size {
			hundredths := value / (unit.size / 100)
			text := strconv.FormatInt(hundredths/100, 10)
			if rest := hundredths % 100; rest > 0 {
				text += strings.TrimSuffix(fmt.Sprintf(".%02d", rest), "0")
			}
			return text + unit.name
		}
	}
	return strconv.FormatInt(value, 10)
}
