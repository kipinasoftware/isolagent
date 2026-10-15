package creds

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// clock is a fake time source. The background refresh reads it from another
// goroutine while tests move it, so it's locked.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// get sends one request over a fresh connection and returns status, the
// Metadata-Flavor response header and the body.
func get(t *testing.T, m *Metadata, path string, flavorHeader bool) (int, string, string) {
	t.Helper()
	host, guest := net.Pipe()
	go m.ServeConn(host)
	defer guest.Close()
	h := ""
	if flavorHeader {
		h = "Metadata-Flavor: Google\r\n"
	}
	go fmt.Fprintf(guest, "GET %s HTTP/1.1\r\nHost: 127.0.0.1:8181\r\n%s\r\n", path, h)
	resp, err := http.ReadResponse(bufio.NewReader(guest), nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Metadata-Flavor"), string(body)
}

func TestMetadata(t *testing.T) {
	c := &clock{t: time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)}
	tokenCalls = 0
	calls := 0
	m := &Metadata{ProjectID: "my-gcp-project", Now: c.now, Token: func() (string, error) {
		calls++
		tokenCalls = calls
		return fmt.Sprintf("ya29.token-%d", calls), nil
	}}

	if status, flavor, body := get(t, m, "/computeMetadata/v1/project/project-id", true); status != 200 || flavor != "Google" || body != "my-gcp-project" {
		t.Errorf("project-id: %d %q %q", status, flavor, body)
	}
	if status, _, _ := get(t, m, "/", true); status != 200 {
		t.Errorf("the GCE check got %d", status)
	}
	if status, _, _ := get(t, m, "/computeMetadata/v1/instance/attributes/ssh-keys", true); status != 404 {
		t.Errorf("an unknown path got %d", status)
	}
	// What the libraries probe: Node's gcp-metadata fetches /computeMetadata/v1/instance
	// and takes a 404 as "not on GCE"; both read the universe domain.
	for _, path := range []string{"/computeMetadata/v1/instance", "/computeMetadata/v1/instance/", "/computeMetadata/v1/project",
		"/computeMetadata/v1/instance/service-accounts/", "/computeMetadata/v1/instance/service-accounts/default/scopes"} {
		if status, flavor, _ := get(t, m, path, true); status != 200 || flavor != "Google" {
			t.Errorf("%s: %d %q", path, status, flavor)
		}
	}
	if _, _, body := get(t, m, "/computeMetadata/v1/universe/universe-domain", true); body != "googleapis.com" {
		t.Errorf("universe domain %q", body)
	}
	// Python's google-auth reads the service account's recursive document.
	_, _, body := get(t, m, "/computeMetadata/v1/instance/service-accounts/default/?recursive=true", true)
	var info struct {
		Email  string
		Scopes []string
	}
	if json.Unmarshal([]byte(body), &info) != nil || info.Email != "default" || len(info.Scopes) != 1 || info.Scopes[0] != cloudPlatformScope {
		t.Errorf("recursive document: %s", body)
	}

	token := func() (string, int) {
		t.Helper()
		status, _, body := get(t, m, "/computeMetadata/v1/instance/service-accounts/default/token?scopes=x", true)
		var tok struct {
			AccessToken string `json:"access_token"`
			ExpiresIn   int    `json:"expires_in"`
			TokenType   string `json:"token_type"`
		}
		if status != 200 || json.Unmarshal([]byte(body), &tok) != nil || tok.TokenType != "Bearer" {
			t.Fatalf("token: %d %q", status, body)
		}
		return tok.AccessToken, tok.ExpiresIn
	}
	if tok, exp := token(); tok != "ya29.token-1" || exp != 45*60 {
		t.Errorf("first token %s, expires in %d", tok, exp)
	}
	c.advance(20 * time.Minute) // cached: same token, less time left, no refresh yet
	if tok, exp := token(); tok != "ya29.token-1" || exp != 25*60 || calls != 1 {
		t.Errorf("after 20 min: %s, %d, %d calls", tok, exp, calls)
	}
	// Past refreshAfter: the old token is served at once, a new one is fetched behind it.
	c.advance(11 * time.Minute)
	if tok, exp := token(); tok != "ya29.token-1" || exp != 14*60 {
		t.Errorf("after 31 min: %s, %d", tok, exp)
	}
	waitFor(t, func() bool { return m.calls() == 2 })
	if tok, exp := token(); tok != "ya29.token-2" || exp != 45*60 {
		t.Errorf("after the refresh: %s, %d", tok, exp)
	}
	if n := m.calls(); n != 2 {
		t.Errorf("gcloud ran %d times, want 2", n)
	}
}

// calls is how many tokens have been fetched, read under the lock the
// background refresh writes under.
func (m *Metadata) calls() int {
	m.fetchMu.Lock()
	defer m.fetchMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	return tokenCalls
}

var tokenCalls int

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestMetadataNeverWaitsForGcloud: with gcloud hung, a request for a token
// older than refreshAfter still gets the cached one immediately, and the
// new one is served once gcloud returns. Only an empty cache waits.
func TestMetadataNeverWaitsForGcloud(t *testing.T) {
	c := &clock{t: time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)}
	release := make(chan struct{})
	calls := 0
	m := &Metadata{ProjectID: "p", Now: c.now, Token: func() (string, error) {
		calls++
		if calls > 1 {
			<-release // gcloud hangs
		}
		return fmt.Sprintf("ya29.token-%d", calls), nil
	}}
	if err := m.Check(); err != nil {
		t.Fatal(err)
	}
	c.advance(31 * time.Minute)
	done := make(chan string)
	go func() {
		_, _, body := get(t, m, "/computeMetadata/v1/instance/service-accounts/default/token", true)
		done <- body
	}()
	select {
	case body := <-done:
		if !strings.Contains(body, "ya29.token-1") {
			t.Errorf("stale request got %s", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a request waited for gcloud")
	}
	// A second request while the refresh hangs: still served, no second gcloud.
	if _, _, body := get(t, m, "/computeMetadata/v1/instance/service-accounts/default/token", true); !strings.Contains(body, "ya29.token-1") {
		t.Errorf("second stale request got %s", body)
	}
	close(release)
	waitFor(t, func() bool {
		_, _, body := get(t, m, "/computeMetadata/v1/instance/service-accounts/default/token", true)
		return strings.Contains(body, "ya29.token-2")
	})
	if calls != 2 {
		t.Errorf("gcloud ran %d times, want 2", calls)
	}
}

// With the Mac's Google login expired, KeepFresh runs gcloud once a
// retryAfter, not on every check; once gcloud works again the token is back.
func TestMetadataKeepFreshBacksOff(t *testing.T) {
	c := &clock{t: time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)}
	var mu sync.Mutex
	calls, loggedIn := 0, false
	m := &Metadata{ProjectID: "p", Now: c.now, Token: func() (string, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if !loggedIn {
			return "", errors.New("gcloud: reauthentication required")
		}
		return "ya29.back", nil
	}}
	n := func() int { mu.Lock(); defer mu.Unlock(); return calls }
	stop := make(chan struct{})
	defer close(stop)
	go m.KeepFresh(stop, time.Millisecond)
	waitFor(t, func() bool { return n() == 1 })
	time.Sleep(50 * time.Millisecond) // about 50 checks
	if got := n(); got != 1 {
		t.Errorf("gcloud ran %d times within retryAfter, want 1", got)
	}
	c.advance(retryAfter)
	waitFor(t, func() bool { return n() == 2 })
	mu.Lock()
	loggedIn = true
	mu.Unlock()
	c.advance(retryAfter)
	waitFor(t, func() bool {
		_, _, body := get(t, m, "/computeMetadata/v1/instance/service-accounts/default/token", true)
		return strings.Contains(body, "ya29.back")
	})
}

// A token's age must count time the Mac slept, which the monotonic clock
// doesn't on macOS, so the fetch time is stored as wall-clock time only.
func TestMetadataFetchedIsWallClock(t *testing.T) {
	m := &Metadata{ProjectID: "p", Token: func() (string, error) { return "ya29.x", nil }}
	if err := m.Check(); err != nil {
		t.Fatal(err)
	}
	if s := m.fetched.String(); strings.Contains(s, "m=") {
		t.Errorf("fetched %s carries a monotonic reading", s)
	}
}

func TestMetadataKeepFresh(t *testing.T) {
	c := &clock{t: time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)}
	var mu sync.Mutex
	calls := 0
	m := &Metadata{ProjectID: "p", Now: c.now, Token: func() (string, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		return fmt.Sprintf("ya29.token-%d", calls), nil
	}}
	stop := make(chan struct{})
	defer close(stop)
	go m.KeepFresh(stop, time.Millisecond)
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return calls == 1 }) // an empty cache is filled
	time.Sleep(20 * time.Millisecond)
	if mu.Lock(); calls != 1 {
		t.Errorf("a fresh token was refreshed (%d calls)", calls)
	}
	mu.Unlock()
	c.advance(31 * time.Minute)
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return calls == 2 })
	if _, _, body := get(t, m, "/computeMetadata/v1/instance/service-accounts/default/token", true); !strings.Contains(body, "ya29.token-2") || !strings.Contains(body, `"expires_in":2700`) {
		t.Errorf("after KeepFresh: %s", body)
	}
	if err := (&Metadata{AWS: &AWS{}}).Check(); err != nil {
		t.Errorf("no Vertex: %v", err)
	}
}

func TestMetadataRequiresFlavorHeader(t *testing.T) {
	m := &Metadata{ProjectID: "p", Token: func() (string, error) { return "secret", nil }}
	status, _, body := get(t, m, "/computeMetadata/v1/instance/service-accounts/default/token", false)
	if status != 403 || body == "secret" {
		t.Errorf("without the header: %d %q", status, body)
	}
}

func TestMetadataTokenFailure(t *testing.T) {
	m := &Metadata{ProjectID: "p", Token: func() (string, error) { return "", errors.New("gcloud: not logged in") }}
	if status, _, body := get(t, m, "/computeMetadata/v1/instance/service-accounts/default/token", true); status != 500 || body != "isolagent: gcloud: not logged in" {
		t.Errorf("got %d %q", status, body)
	}
}

func TestGcloudToken(t *testing.T) {
	tok, err := GcloudToken(fakeRun(map[string]string{"gcloud auth application-default print-access-token": "ya29.abc"}))()
	if err != nil || tok != "ya29.abc" {
		t.Errorf("got %q, %v", tok, err)
	}
	if _, err := GcloudToken(fakeRun(nil))(); err == nil {
		t.Error("missing gcloud gave no error")
	}
	if _, err := GcloudToken(fakeRun(map[string]string{"gcloud auth application-default print-access-token": ""}))(); err == nil {
		t.Error("empty output gave no error")
	}
}

func TestMetadataCheck(t *testing.T) {
	calls := 0
	m := &Metadata{ProjectID: "p", Token: func() (string, error) { calls++; return "ya29.x", nil }}
	if err := m.Check(); err != nil || calls != 1 {
		t.Errorf("check: %v, %d calls", err, calls)
	}
	if _, _, body := get(t, m, "/computeMetadata/v1/instance/service-accounts/default/token", true); !strings.Contains(body, "ya29.x") || calls != 1 {
		t.Errorf("after check: %s, %d calls (want the cached token)", body, calls)
	}
	bad := &Metadata{ProjectID: "p", Token: func() (string, error) { return "", errors.New("gcloud: no ADC") }}
	if err := bad.Check(); err == nil || !strings.Contains(err.Error(), "no ADC") || !strings.Contains(err.Error(), "gcloud auth application-default login") {
		t.Errorf("failing gcloud: %v", err)
	}
	if err := (&Metadata{AWS: &AWS{}}).Check(); err != nil {
		t.Errorf("no Vertex: %v", err)
	}
}
