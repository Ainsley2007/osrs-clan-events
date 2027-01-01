package firebase

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestParseOSRSConfig(t *testing.T) {
	got, err := parseOSRSConfig(
		`[{"name":"Vorkath","bosses_to_track":["Vorkath"],"points_per_kc":1.5,"threshold_kc":50}]`,
		`[{"name":"Attack","xp_threshold":1000,"points_per_xp":0.001}]`,
	)
	if err != nil {
		t.Fatalf("parseOSRSConfig: %v", err)
	}
	want := &OSRSConfig{
		Bosses: []BossConfig{{Name: "Vorkath", BossesToTrack: []string{"Vorkath"}, PointsPerKC: 1.5, ThresholdKC: 50}},
		Skills: []SkillConfig{{Name: "Attack", XPThreshold: 1000, PointsPerXP: 0.001}},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("parseOSRSConfig() mismatch (-want +got):\n%s", diff)
	}
}

// A picture is optional, and a mistake in it does not cost the pool.
func TestParsePictures(t *testing.T) {
	got, err := parseOSRSConfig(
		`[{"name":"Nex","image_url":"https://pictures.example/nex.png"},{"name":"Zulrah","image_url":5},{"name":"Vorkath","image_url":null}]`,
		`[{"name":"Attack","image_url":{"a":1}},{"name":"Fishing","image_url":"fishing.png"}]`,
	)
	if err != nil {
		t.Fatalf("parseOSRSConfig: %v", err)
	}
	want := &OSRSConfig{
		Bosses: []BossConfig{{Name: "Nex", ImageURL: "https://pictures.example/nex.png"}, {Name: "Zulrah"}, {Name: "Vorkath"}},
		Skills: []SkillConfig{{Name: "Attack"}, {Name: "Fishing", ImageURL: "fishing.png"}},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("parseOSRSConfig() mismatch (-want +got):\n%s", diff)
	}
}

func TestParseOSRSConfigErrors(t *testing.T) {
	tests := []struct {
		name                   string
		bosses, skills         string
		wantMissing, wantParse string // parameter named by the error
	}{
		{"no bosses", "", "[]", "osrs_bosses", ""},
		{"no skills", "[]", "", "osrs_skills", ""},
		{"bad bosses", "{", "[]", "", "osrs_bosses"},
		{"bad skills", "[]", `[{"name":1}]`, "", "osrs_skills"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseOSRSConfig(tt.bosses, tt.skills)
			var notFound *ConfigNotFoundError
			var parseErr *ConfigParseError
			switch {
			case tt.wantMissing != "":
				if !errors.As(err, &notFound) || notFound.ParameterName != tt.wantMissing {
					t.Errorf("error = %v, want ConfigNotFoundError for %s", err, tt.wantMissing)
				}
			default:
				if !errors.As(err, &parseErr) || parseErr.ParameterName != tt.wantParse {
					t.Errorf("error = %v, want ConfigParseError for %s", err, tt.wantParse)
				}
				if errors.Unwrap(parseErr) == nil {
					t.Errorf("ConfigParseError does not unwrap to the JSON error")
				}
			}
		})
	}
}

func TestConfigErrorMessages(t *testing.T) {
	if got, want := (&ConfigNotFoundError{ParameterName: "osrs_bosses"}).Error(), "config parameter not found: osrs_bosses"; got != want {
		t.Errorf("ConfigNotFoundError.Error() = %q, want %q", got, want)
	}
	err := &ConfigParseError{ParameterName: "osrs_skills", Err: errors.New("unexpected end of JSON input")}
	if got, want := err.Error(), "failed to parse config parameter osrs_skills: unexpected end of JSON input"; got != want {
		t.Errorf("ConfigParseError.Error() = %q, want %q", got, want)
	}
}

func TestExtractProjectIDFromFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		return path
	}

	got, err := extractProjectIDFromFile(write("ok.json", `{"project_id":"clan-bot"}`))
	if err != nil || got != "clan-bot" {
		t.Errorf("extractProjectIDFromFile(valid) = %q, %v, want clan-bot", got, err)
	}

	for name, path := range map[string]string{
		"empty path":    "",
		"missing file":  filepath.Join(dir, "nope.json"),
		"bad JSON":      write("bad.json", "{"),
		"no project_id": write("none.json", `{"type":"service_account"}`),
	} {
		if _, err := extractProjectIDFromFile(path); err == nil {
			t.Errorf("extractProjectIDFromFile(%s) error = nil, want an error", name)
		}
	}

	if _, err := New(t.Context(), ""); err == nil {
		t.Error("New(\"\") error = nil, want an error")
	}
}
