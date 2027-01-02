package splits

import (
	"strings"
	"testing"
)

func TestParseValue(t *testing.T) {
	for text, want := range map[string]int64{
		"45m": 45_000_000, "45 M": 45_000_000, " 45M ": 45_000_000, "1.2b": 1_200_000_000, "1,2b": 1_200_000_000, "1.25B": 1_250_000_000,
		"45000000": 45_000_000, "45,000,000": 45_000_000, "45.000.000": 45_000_000, "45 000 000": 45_000_000, "10,000,000": 10_000_000,
		"10m": 10_000_000, "10000k": 10_000_000, "1500m": 1_500_000_000, "0.05b": 50_000_000, "1.234b": 1_234_000_000, "12.3456m": 12_345_600,
		"1234.567m": 1_234_567_000, "10.000001m": 10_000_001, "10b": 10_000_000_000,
	} {
		if got, err := ParseValue(text); err != nil || got != want {
			t.Errorf("ParseValue(%q) = %d, %v, want %d", text, got, err, want)
		}
	}
}

func TestParseValueRefusesWhatIsUnclear(t *testing.T) {
	for _, text := range []string{
		"", "45", "999", "0", "1200b", "10.1b", "99999999999999999999", "99999999999999999999b", "-45m", "+45m", "45mm", "45m gp", "m", ".5b", "5.m",
		"1.500m", "1,500m", "1.500k", "1,234,567k", "45,00,000", "45,000.000", "4500,000", "0,045,000,000", "1.2", "1.1234567891b", "0.0005k", "1e9", "forty",
	} {
		if got, err := ParseValue(text); err == nil || !strings.Contains(err.Error(), "`45m`") {
			t.Errorf("ParseValue(%q) = %d, %v, want an error with an example", text, got, err)
		}
	}
}

func TestParseValueBelowTheMinimum(t *testing.T) {
	for text, understood := range map[string]string{"850k": "850K", "999,999": "999.99K", "5m": "5M", "9,999,999": "9.99M", "9.999999m": "9.99M", "0.5m": "500K", "45k": "45K", "45.000": "45K", "0m": "0"} {
		if got, err := ParseValue(text); err == nil || err.Error() != "a split starts at 10M, and this is "+understood {
			t.Errorf("ParseValue(%q) = %d, %v, want that a split starts at 10M", text, got, err)
		}
	}
}

func TestFormatValue(t *testing.T) {
	for value, want := range map[int64]string{
		1_000_000: "1M", 9_999_999: "9.99M", 10_000_000: "10M", 45_500_000: "45.5M", 999_999_999: "999.99M", 1_600_000_000: "1.6B", 1_050_000_000: "1.05B",
	} {
		if got := FormatValue(value); got != want {
			t.Errorf("FormatValue(%d) = %q, want %q", value, got, want)
		}
	}
}

func TestCleanDropName(t *testing.T) {
	for text, want := range map[string]string{
		"Twisted bow":                                  "Twisted bow",
		"  Scythe of vitur (uncharged) ":               "Scythe of vitur (uncharged)",
		"Zaryte vambraces & Nihil's horn":              "Zaryte vambraces & Nihil's horn",
		"**__Tbow__** `x` ||y||":                       "Tbow x y",
		"@everyone <@123> [a](https://evil.example/x)": "everyone 123 a (https evil.example x)",
		"line one\n# line two":                         "line one line two",
		"***":                                          "",
		strings.Repeat("é", 500):                       strings.Repeat("é", 50),
	} {
		if got := cleanDropName(text); got != want {
			t.Errorf("cleanDropName(%q) = %q, want %q", text, got, want)
		}
	}
}
