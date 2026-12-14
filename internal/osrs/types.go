package osrs

// PlayerStats is a player's hiscores entry.
type PlayerStats struct {
	Name       string     `json:"name"`
	Skills     []Skill    `json:"skills"`
	Activities []Activity `json:"activities"`
}

// Skill is a player's rank, level and XP in one skill.
type Skill struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Rank  int    `json:"rank"`
	Level int    `json:"level"`
	XP    int64  `json:"xp"`
}

// Activity is a player's rank and score (such as boss KC) in one activity.
type Activity struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Rank  int    `json:"rank"`
	Score int    `json:"score"`
}
