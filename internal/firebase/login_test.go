package firebase

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeGoogle has a login server and the server of Remote Config.
type fakeGoogle struct {
	*httptest.Server
	silent  atomic.Bool  // the login gets no answer
	expires atomic.Int64 // seconds that a token is valid
	logins  atomic.Int64
	hanging atomic.Int64 // logins that wait for an answer
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	g := &fakeGoogle{}
	g.expires.Store(3600)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("assertion") == "" { // also reads the body, without which a hang-up stays unnoticed
			http.Error(w, "no assertion", http.StatusBadRequest)
			return
		}
		g.logins.Add(1)
		if g.silent.Load() {
			g.hanging.Add(1)
			defer g.hanging.Add(-1)
			<-r.Context().Done()
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "secret", "token_type": "Bearer", "expires_in": g.expires.Load()})
	})
	mux.HandleFunc("GET /v1/projects/clan-bot/namespaces/firebase-server/serverRemoteConfig", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			http.Error(w, "{}", http.StatusUnauthorized)
			return
		}
		value := func(text string) map[string]any {
			return map[string]any{"defaultValue": map[string]string{"value": text}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"parameters": map[string]any{
			"osrs_bosses": value(`[{"name":"Vorkath"}]`), "osrs_skills": value(`[{"name":"Fishing"}]`),
		}})
	})
	g.Server = httptest.NewServer(mux)
	t.Cleanup(g.Close)
	return g
}

// RoundTrip sends the requests for Firebase to the fake.
func (g *fakeGoogle) RoundTrip(r *http.Request) (*http.Response, error) {
	server, err := url.Parse(g.URL)
	if err != nil {
		return nil, err
	}
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = server.Scheme, server.Host
	return http.DefaultTransport.RoundTrip(r)
}

// client returns a client with a key that was made for this test. Its context is
// the one from the start of the bot, which has no time limit.
func (g *fakeGoogle) client(t *testing.T) *RemoteConfigClient {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	file, err := json.Marshal(map[string]string{
		"type": "service_account", "project_id": "clan-bot", "client_email": "bot@clan-bot.example", "private_key_id": "1",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})), "token_uri": g.URL + "/token",
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "key.json")
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	app, err := newClient(context.Background(), path, g)
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	client, err := NewRemoteConfigClient(context.Background(), app.App)
	if err != nil {
		t.Fatalf("NewRemoteConfigClient: %v", err)
	}
	return client
}

func fetch(client *RemoteConfigClient, limit time.Duration) (took time.Duration, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	began := time.Now()
	config, err := client.FetchOSRSConfig(ctx)
	if err == nil && (len(config.Bosses) != 1 || len(config.Skills) != 1) {
		panic("the pools are not those of the fake")
	}
	return time.Since(began), err
}

// A login without an answer takes no more time than each caller has, also for
// those who call at the same time, and leaves nothing behind.
func TestALoginWithoutAnswerHoldsUpNobody(t *testing.T) {
	google := newFakeGoogle(t)
	google.silent.Store(true)
	client := google.client(t)

	const limit = 300 * time.Millisecond
	var callers sync.WaitGroup
	slow, cancelSlow := context.WithCancel(context.Background())
	callers.Go(func() {
		if _, err := client.FetchOSRSConfig(slow); err == nil {
			t.Error("FetchOSRSConfig without a login = nil error")
		}
	})
	waitFor(t, "the login of the slow caller", func() bool { return google.hanging.Load() == 1 })
	for range 5 {
		callers.Go(func() {
			took, err := fetch(client, limit)
			if err == nil || took > limit+2*time.Second {
				t.Errorf("FetchOSRSConfig = %v after %v, want an error after %v", err, took, limit)
			}
		})
	}
	waitFor(t, "only the slow caller to be left", func() bool { return google.logins.Load() == 6 && google.hanging.Load() == 1 })

	google.silent.Store(false)
	if _, err := fetch(client, 10*time.Second); err != nil {
		t.Errorf("FetchOSRSConfig while Google answers again: %v", err)
	}
	cancelSlow()
	callers.Wait()
	waitFor(t, "no login to be left", func() bool { return google.hanging.Load() == 0 })
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("waited too long for %s", what)
		}
	}
}

func TestALoginIsUsedUntilItExpires(t *testing.T) {
	google := newFakeGoogle(t)
	client := google.client(t)
	for range 3 {
		if _, err := fetch(client, 10*time.Second); err != nil {
			t.Fatalf("FetchOSRSConfig: %v", err)
		}
	}
	if n := google.logins.Load(); n != 1 {
		t.Errorf("%d logins for three requests, want 1", n)
	}

	google.expires.Store(1)
	client = google.client(t)
	google.logins.Store(0)
	for range 2 {
		if _, err := fetch(client, 10*time.Second); err != nil {
			t.Fatalf("FetchOSRSConfig: %v", err)
		}
	}
	if n := google.logins.Load(); n != 2 {
		t.Errorf("%d logins for two requests with a token that expires, want 2", n)
	}
}
