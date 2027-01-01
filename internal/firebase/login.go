package firebase

import (
	"context"
	"net/http"
	"sync"

	"cloud.google.com/go/auth"
)

// scopes is what the Admin SDK of Firebase asks for.
var scopes = []string{
	"https://www.googleapis.com/auth/cloud-platform",
	"https://www.googleapis.com/auth/datastore",
	"https://www.googleapis.com/auth/devstorage.full_control",
	"https://www.googleapis.com/auth/firebase",
	"https://www.googleapis.com/auth/identitytoolkit",
	"https://www.googleapis.com/auth/userinfo.email",
}

// loginTransport logs in at Google for the requests that it sends. The
// transports of Google's libraries let all requests wait for one login, however
// little time they have. Here a request without a valid token logs in by itself
// and only for as long as its context allows, so none waits for another and no
// login outlives its request.
type loginTransport struct {
	base  http.RoundTripper
	login auth.TokenProvider // without a cache

	mu    sync.Mutex // never held during a login
	token *auth.Token
}

// RoundTrip implements http.RoundTripper.
func (t *loginTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	token, err := t.validToken(r.Context())
	if err != nil {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, err
	}
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+token.Value)
	return t.base.RoundTrip(r)
}

func (t *loginTransport) validToken(ctx context.Context) (*auth.Token, error) {
	t.mu.Lock()
	token := t.token
	t.mu.Unlock()
	if token.IsValid() {
		return token, nil
	}
	token, err := t.login.Token(ctx)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.token = token
	return token, nil
}
