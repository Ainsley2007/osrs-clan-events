// Package firebase reads the BOTW and SOTW pools from Firebase Remote Config.
package firebase

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"cloud.google.com/go/auth"
	firebase "firebase.google.com/go/v4"
	"google.golang.org/api/option"
	htransport "google.golang.org/api/transport/http"
)

// Client is a Firebase app.
type Client struct {
	App *firebase.App
}

// New initializes Firebase using the service-account key in credentialsFile.
func New(ctx context.Context, credentialsFile string) (*Client, error) {
	google, _, err := htransport.NewClient(ctx, option.WithoutAuthentication())
	if err != nil {
		return nil, err
	}
	return newClient(ctx, credentialsFile, google.Transport)
}

// newClient sends the requests to Firebase through base, after a login.
func newClient(ctx context.Context, credentialsFile string, base http.RoundTripper) (*Client, error) {
	key, err := readServiceAccount(credentialsFile)
	if err != nil {
		return nil, err
	}
	login, err := auth.New2LOTokenProvider(&auth.Options2LO{
		Email:        key.ClientEmail,
		PrivateKey:   []byte(key.PrivateKey),
		PrivateKeyID: key.PrivateKeyID,
		TokenURL:     cmp.Or(key.TokenURI, "https://oauth2.googleapis.com/token"),
		Scopes:       scopes,
	})
	if err != nil {
		return nil, fmt.Errorf("use credentials file: %w", err)
	}

	app, err := firebase.NewApp(ctx, &firebase.Config{ProjectID: key.ProjectID},
		option.WithHTTPClient(&http.Client{Transport: &loginTransport{base: base, login: login}}))
	if err != nil {
		return nil, err
	}

	return &Client{App: app}, nil
}

// serviceAccount is a key file of Google.
type serviceAccount struct {
	ProjectID    string `json:"project_id"`
	ClientEmail  string `json:"client_email"`
	PrivateKey   string `json:"private_key"`
	PrivateKeyID string `json:"private_key_id"`
	TokenURI     string `json:"token_uri"`
}

func readServiceAccount(credentialsFile string) (*serviceAccount, error) {
	if credentialsFile == "" {
		return nil, fmt.Errorf("credentials file not provided")
	}

	data, err := os.ReadFile(credentialsFile)
	if err != nil {
		return nil, fmt.Errorf("read credentials file: %w", err)
	}

	var key serviceAccount
	if err := json.Unmarshal(data, &key); err != nil {
		return nil, fmt.Errorf("parse credentials file: %w", err)
	}

	if key.ProjectID == "" {
		return nil, fmt.Errorf("project_id not found in credentials file")
	}

	return &key, nil
}

// RemoteConfig returns a client for the app's Remote Config.
func (c *Client) RemoteConfig(ctx context.Context) (*RemoteConfigClient, error) {
	return NewRemoteConfigClient(ctx, c.App)
}
