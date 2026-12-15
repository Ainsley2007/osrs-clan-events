package firebase

import (
	"context"
	"encoding/json"
	"fmt"
	"log"

	firebase "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/remoteconfig"
)

// RemoteConfigClient reads the event pools from Firebase Remote Config.
type RemoteConfigClient struct {
	client *remoteconfig.Client
}

// NewRemoteConfigClient returns a RemoteConfigClient for app.
func NewRemoteConfigClient(ctx context.Context, app *firebase.App) (*RemoteConfigClient, error) {
	client, err := app.RemoteConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("initialize remote config client: %w", err)
	}

	return &RemoteConfigClient{
		client: client,
	}, nil
}

// FetchOSRSConfig fetches the current boss and skill pools.
func (rc *RemoteConfigClient) FetchOSRSConfig(ctx context.Context) (*OSRSConfig, error) {
	template, err := rc.client.GetServerTemplate(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("fetch remote config template: %w", err)
	}

	config, err := template.Evaluate(nil)
	if err != nil {
		return nil, fmt.Errorf("evaluate remote config template: %w", err)
	}

	osrsConfig, err := parseOSRSConfig(config.GetString("osrs_bosses"), config.GetString("osrs_skills"))
	if err != nil {
		return nil, err
	}
	log.Println("Firebase Remote Config: fetch success")
	return osrsConfig, nil
}

// parseOSRSConfig decodes the osrs_bosses and osrs_skills parameters.
func parseOSRSConfig(bossesJSON, skillsJSON string) (*OSRSConfig, error) {
	if bossesJSON == "" {
		return nil, &ConfigNotFoundError{ParameterName: "osrs_bosses"}
	}
	if skillsJSON == "" {
		return nil, &ConfigNotFoundError{ParameterName: "osrs_skills"}
	}

	var bosses []BossConfig
	if err := json.Unmarshal([]byte(bossesJSON), &bosses); err != nil {
		return nil, &ConfigParseError{ParameterName: "osrs_bosses", Err: err}
	}
	var skills []SkillConfig
	if err := json.Unmarshal([]byte(skillsJSON), &skills); err != nil {
		return nil, &ConfigParseError{ParameterName: "osrs_skills", Err: err}
	}
	return &OSRSConfig{Bosses: bosses, Skills: skills}, nil
}
