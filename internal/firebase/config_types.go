package firebase

import (
	"encoding/json"
	"fmt"
)

// BossConfig is a BOTW option in the Remote Config pool.
type BossConfig struct {
	Name          string   `json:"name"`
	BossesToTrack []string `json:"bosses_to_track"`
	PointsPerKC   float64  `json:"points_per_kc"`
	ThresholdKC   int      `json:"threshold_kc"`
	ImageURL      Link     `json:"image_url"`
}

// SkillConfig is a SOTW option in the Remote Config pool.
type SkillConfig struct {
	Name        string  `json:"name"`
	XPThreshold int     `json:"xp_threshold"`
	PointsPerXP float64 `json:"points_per_xp"`
	ImageURL    Link    `json:"image_url"`
}

// Link is a web address as somebody typed it. A value that is not text counts as
// no link, so that a mistake in a picture never costs the whole pool.
type Link string

// UnmarshalJSON implements json.Unmarshaler.
func (l *Link) UnmarshalJSON(data []byte) error {
	var text string
	if json.Unmarshal(data, &text) != nil {
		text = ""
	}
	*l = Link(text)
	return nil
}

// OSRSConfig is the pool of bosses and skills events are picked from.
type OSRSConfig struct {
	Bosses []BossConfig
	Skills []SkillConfig
}

// ConfigNotFoundError is returned when a Remote Config parameter is missing.
type ConfigNotFoundError struct {
	ParameterName string
}

func (e *ConfigNotFoundError) Error() string {
	return fmt.Sprintf("config parameter not found: %s", e.ParameterName)
}

// ConfigParseError is returned when a Remote Config parameter is not valid JSON.
type ConfigParseError struct {
	ParameterName string
	Err           error
}

func (e *ConfigParseError) Error() string {
	return fmt.Sprintf("failed to parse config parameter %s: %v", e.ParameterName, e.Err)
}

// Unwrap returns the JSON error.
func (e *ConfigParseError) Unwrap() error { return e.Err }
