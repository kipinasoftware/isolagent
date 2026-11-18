package creds

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// tokenLifetime is how long a token from gcloud is handed out. Google's
// access tokens last an hour; stopping well before that keeps a request from
// leaving with one about to expire.
const tokenLifetime = 45 * time.Minute

// refreshAfter is the age at which a token is replaced in the background.
// gcloud takes seconds to print a token (10 s and more on some Macs), and
// Google's libraries give the metadata server 3 s, so a guest request must
// never wait for gcloud: a token older than this is still served while a new
// one is fetched, and only an empty cache (or a token past tokenLifetime,
// which KeepFresh prevents) blocks.
const refreshAfter = 30 * time.Minute

// retryAfter is how long KeepFresh waits after a failed fetch before running
// gcloud again. Without it, a Mac whose Google login has expired would run
// gcloud on every check, every few seconds, until you log in. Requests don't
// wait for it: they still try gcloud themselves.
const retryAfter = time.Minute

// Metadata answers like the GCE metadata server, the part Google's auth
// libraries use: an access token and the project id. The guest finds it
// through GCE_METADATA_HOST, so no credentials file ever enters the VM; the
// refresh token stays on the Mac and a leaked access token dies within the hour.
type Metadata struct {
	AWS       *AWS // when set, also /aws/<profile> (see AWS); nil leaves it out
	ProjectID string
	Token     func() (string, error) // a fresh access token, e.g. GcloudToken
	Now       func() time.Time       // nil means time.Now; tests replace it

	mu         sync.Mutex // guards the fields below
	token      string
	fetched    time.Time
	refreshing bool      // a background refresh is under way
	failed     time.Time // when Token last failed; zero after a success

	fetchMu sync.Mutex // one call to Token at a time
}

// GcloudToken gets an access token from the Mac's application-default login.
func GcloudToken(run Runner) func() (string, error) {
	return func() (string, error) {
		t, err := run("gcloud", "auth", "application-default", "print-access-token")
		if err == nil && t == "" {
			err = fmt.Errorf("gcloud printed no token")
		}
		return t, err
	}
}

// ServeConn answers HTTP requests on one connection from the guest.
func (m *Metadata) ServeConn(c net.Conn) {
	defer c.Close()
	rr := proto.NewRequestReader(c)
	for {
		req, err := rr.ReadRequest()
		if err != nil {
			return
		}
		status, ctype, body := m.answer(req)
		fmt.Fprintf(c, "HTTP/1.1 %d %s\r\nMetadata-Flavor: Google\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n%s",
			status, http.StatusText(status), ctype, len(body), body)
	}
}

// cloudPlatformScope is the one scope the token has, as far as the guest is
// told: gcloud's application-default tokens carry it.
const cloudPlatformScope = "https://www.googleapis.com/auth/cloud-platform"

// answer handles one request. Like the real server, it requires the
// Metadata-Flavor: Google header, which a browser-style request forgery can't set.
//
// The paths are the ones Google's auth libraries use. Node's gcp-metadata
// decides it's on GCE by fetching /computeMetadata/v1/instance (a 404 means
// "not GCE"), Python's by fetching / and reading the service account's
// recursive document, and both read the universe domain and the project id.
func (m *Metadata) answer(req *http.Request) (status int, contentType, body string) {
	if profile, ok := strings.CutPrefix(req.URL.Path, "/aws/"); ok && m.AWS != nil {
		return m.AWS.answer(req, profile)
	}
	if m.Token == nil {
		return http.StatusNotFound, "text/plain", "not found" // no Google credentials configured
	}
	if req.Header.Get("Metadata-Flavor") != "Google" {
		return http.StatusForbidden, "text/plain", "Missing Metadata-Flavor: Google header"
	}
	const sa = "/computeMetadata/v1/instance/service-accounts/default"
	switch strings.TrimSuffix(req.URL.Path, "/") {
	case "": // Python's "am I on GCE" ping
		return http.StatusOK, "text/plain", "computeMetadata/"
	case "/computeMetadata", "/computeMetadata/v1":
		return http.StatusOK, "text/plain", "instance/\nproject/\nuniverse/\n"
	case "/computeMetadata/v1/instance": // Node's "am I on GCE" check
		return http.StatusOK, "text/plain", "service-accounts/\n"
	case "/computeMetadata/v1/project":
		return http.StatusOK, "text/plain", "project-id\n"
	case "/computeMetadata/v1/project/project-id":
		return http.StatusOK, "text/plain", m.ProjectID
	case "/computeMetadata/v1/universe", "/computeMetadata/v1/universe/universe-domain":
		return http.StatusOK, "text/plain", "googleapis.com"
	case "/computeMetadata/v1/instance/service-accounts":
		return http.StatusOK, "text/plain", "default/\n"
	case sa:
		if req.URL.Query().Get("recursive") == "true" {
			b, _ := json.Marshal(map[string]any{"aliases": []string{"default"}, "email": "default", "scopes": []string{cloudPlatformScope}})
			return http.StatusOK, "application/json", string(b)
		}
		return http.StatusOK, "text/plain", "aliases\nemail\nscopes\ntoken\n"
	case sa + "/aliases", sa + "/email":
		return http.StatusOK, "text/plain", "default"
	case sa + "/scopes":
		return http.StatusOK, "text/plain", cloudPlatformScope + "\n"
	case sa + "/token":
		token, expiresIn, err := m.currentToken()
		if err != nil {
			return http.StatusInternalServerError, "text/plain", "isolagent: " + err.Error()
		}
		b, _ := json.Marshal(map[string]any{"access_token": token, "expires_in": expiresIn, "token_type": "Bearer"})
		return http.StatusOK, "application/json", string(b)
	}
	return http.StatusNotFound, "text/plain", "not found"
}

// Check gets a token now, so a Mac without a usable gcloud login is reported
// when the sandbox starts rather than at the agent's first request. The
// error says what to run.
func (m *Metadata) Check() error {
	if m.Token == nil {
		return nil
	}
	if _, _, err := m.currentToken(); err != nil {
		return fmt.Errorf("vertex: no Google access token: %w\n  run: gcloud auth application-default login", err)
	}
	return nil
}

func (m *Metadata) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// currentToken returns a token and the seconds it's still good for. A cached
// token younger than tokenLifetime is returned at once; past refreshAfter it
// also starts a background refresh. Otherwise the caller waits for one.
func (m *Metadata) currentToken() (string, int, error) {
	m.mu.Lock()
	age := m.now().Sub(m.fetched)
	if m.token != "" && age < tokenLifetime {
		token, left := m.token, int((tokenLifetime - age).Seconds())
		if age >= refreshAfter && !m.refreshing {
			m.refreshing = true
			go m.refresh()
		}
		m.mu.Unlock()
		return token, left, nil
	}
	m.mu.Unlock()
	token, fetched, err := m.refresh()
	if err != nil {
		return "", 0, err
	}
	return token, int((tokenLifetime - m.now().Sub(fetched)).Seconds()), nil
}

// refresh gets a new token from Token and caches it. Calls are serialized,
// and one that finds a token another call just fetched returns that instead
// of running gcloud again. On failure the cached token (if any) stays.
func (m *Metadata) refresh() (string, time.Time, error) {
	m.fetchMu.Lock()
	defer m.fetchMu.Unlock()
	m.mu.Lock()
	if m.token != "" && m.now().Sub(m.fetched) < refreshAfter {
		token, fetched := m.token, m.fetched
		m.refreshing = false
		m.mu.Unlock()
		return token, fetched, nil
	}
	m.mu.Unlock()

	token, err := m.Token()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.refreshing = false
	if err != nil {
		m.failed = m.now().Round(0) // wall-clock, like fetched below
		return m.token, m.fetched, err
	}
	m.failed = time.Time{}
	// Round(0) drops the monotonic reading, so ages are wall-clock time. On
	// macOS the monotonic clock stops while the Mac sleeps: a token fetched
	// before a night's sleep would still look minutes old, and be served
	// hours after Google expired it.
	m.token, m.fetched = token, m.now().Round(0)
	return token, m.fetched, nil
}

// KeepFresh replaces the token in the background once it's refreshAfter
// old, checking every interval, until stop is closed. It covers a sandbox
// that's idle between refreshAfter and tokenLifetime, whose next request
// would otherwise wait for gcloud, and a Mac that slept past the token's
// life: ages are wall-clock (see refresh), so the first check after wake
// sees the expired token and starts the fetch. Keep interval short: after
// wake a ticker fires only once the rest of its period has passed on the
// monotonic clock, and until the fetch is done requests wait for gcloud.
// After a failure it waits retryAfter before trying again.
func (m *Metadata) KeepFresh(stop <-chan struct{}, interval time.Duration) {
	if m.Token == nil {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			m.mu.Lock()
			now := m.now()
			stale := m.token == "" || now.Sub(m.fetched) >= refreshAfter
			due := stale && now.Sub(m.failed) >= retryAfter
			m.mu.Unlock()
			if due {
				m.refresh()
			}
		}
	}
}
