package teams

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/StarGames2025/Logger"

	"github.com/peniel-r/chatterm/internal/state"
)

var testLogger *Logger.Logger

// The logger keeps its file open, so it is shared and created outside
// t.TempDir (which cannot remove open files on Windows).
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "teams-test")
	if err != nil {
		panic(err)
	}
	if testLogger, err = Logger.NewLogger(Logger.ERROR, filepath.Join(dir, "test.log"), false); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

// call is one request the fake received.
type call struct {
	Method, Path string
	Body         map[string]any
}

// fakeMicrosoft is the login server and Microsoft Graph in one.
type fakeMicrosoft struct {
	srv *httptest.Server

	mu            sync.Mutex
	pendingPolls  int    // token polls answered "authorization_pending" first
	refreshError  string // an OAuth error code refresh requests get, if set
	revoked       bool   // Graph answers 401 and refresh fails with invalid_grant
	deviceCodes   int
	refreshes     int
	throttleFirst bool // the first Graph request gets a 429
	chats         []chat
	messages      map[string][]chatMessage // by chat ID
	calls         []call
	tokenN        int
}

func newFake(t *testing.T) *fakeMicrosoft {
	f := &fakeMicrosoft{messages: map[string][]chatMessage{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMicrosoft) config(t *testing.T) Config {
	return Config{
		ClientID: "client-1", Tenant: "contoso",
		LoginURL: f.srv.URL + "/login", GraphURL: f.srv.URL + "/graph",
		TokenFile:      filepath.Join(t.TempDir(), "teams-token.json"),
		PollInterval:   20 * time.Millisecond,
		DeviceInterval: 5 * time.Millisecond,
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// jwt is an access token that carries the tenant claim.
func jwt(n int) string {
	claims, _ := json.Marshal(map[string]any{"tid": "tenant-1", "n": n})
	return "h." + base64.RawURLEncoding.EncodeToString(claims) + ".s"
}

func (f *fakeMicrosoft) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case strings.HasPrefix(r.URL.Path, "/login/"):
		f.serveLogin(w, r)
	case strings.HasPrefix(r.URL.Path, "/graph/"):
		f.serveGraph(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeMicrosoft) serveLogin(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	switch {
	case strings.HasSuffix(r.URL.Path, "/devicecode"):
		f.deviceCodes++
		writeJSON(w, 200, map[string]any{"device_code": "dev-1", "user_code": "ABCD-1234",
			"verification_uri": "https://microsoft.com/devicelogin", "expires_in": 900, "interval": 1})
	case r.Form.Get("grant_type") == "refresh_token":
		f.refreshes++
		if f.revoked {
			writeJSON(w, 400, map[string]any{"error": "invalid_grant", "error_description": "revoked"})
			return
		}
		if f.refreshError != "" {
			writeJSON(w, 400, map[string]any{"error": f.refreshError, "error_description": "no"})
			f.refreshError = ""
			return
		}
		f.tokenN++
		writeJSON(w, 200, map[string]any{"access_token": jwt(f.tokenN), "expires_in": 3600})
	default: // the device code is being polled
		if f.pendingPolls > 0 {
			f.pendingPolls--
			writeJSON(w, 400, map[string]any{"error": "authorization_pending"})
			return
		}
		f.tokenN++
		writeJSON(w, 200, map[string]any{"access_token": jwt(f.tokenN), "refresh_token": "refresh-1", "expires_in": 3600})
	}
}

func (f *fakeMicrosoft) serveGraph(w http.ResponseWriter, r *http.Request) {
	if f.revoked {
		writeJSON(w, 401, map[string]any{"error": map[string]any{"code": "InvalidAuthenticationToken", "message": "revoked"}})
		return
	}
	if f.throttleFirst {
		f.throttleFirst = false
		w.Header().Set("Retry-After", "0")
		writeJSON(w, 429, map[string]any{"error": map[string]any{"code": "TooManyRequests"}})
		return
	}
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer h.") {
		writeJSON(w, 401, map[string]any{"error": map[string]any{"code": "InvalidAuthenticationToken"}})
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/graph")
	if r.Method != http.MethodGet {
		var body map[string]any
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			json.Unmarshal(b, &body)
		}
		f.calls = append(f.calls, call{r.Method, path, body})
		if strings.HasSuffix(path, "/messages") || strings.HasSuffix(path, "/replyWithQuote") {
			writeJSON(w, 201, map[string]any{"id": "sent-1", "createdDateTime": time.Now().UTC()})
			return
		}
		w.WriteHeader(204)
		return
	}
	switch {
	case path == "/me":
		writeJSON(w, 200, identity{ID: "me-id", DisplayName: "Me Myself"})
	case path == "/me/chats":
		writeJSON(w, 200, map[string]any{"value": f.chats})
	case strings.HasPrefix(path, "/chats/") && strings.HasSuffix(path, "/messages"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/chats/"), "/messages")
		msgs := append([]chatMessage(nil), f.messages[id]...)
		if filter := r.URL.Query().Get("$filter"); filter != "" {
			after, _ := time.Parse(time.RFC3339, strings.TrimPrefix(filter, "lastModifiedDateTime gt "))
			kept := msgs[:0]
			for _, m := range msgs {
				if m.LastModifiedDateTime.After(after) {
					kept = append(kept, m)
				}
			}
			msgs = kept
		}
		sort.Slice(msgs, func(i, j int) bool { return msgs[i].LastModifiedDateTime.After(msgs[j].LastModifiedDateTime) })
		writeJSON(w, 200, map[string]any{"value": msgs})
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeMicrosoft) update(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fakeMicrosoft) callLog() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]call(nil), f.calls...)
}

// readyHost has a frontend connected already.
type readyHost struct{}

func (readyHost) WaitClient() {}

func newState(t *testing.T) *state.AppState {
	return state.New(nil, testLogger)
}

// waitFor polls cond until it holds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func start(t *testing.T, s *state.AppState, cfg Config) *Teams {
	t.Helper()
	tm := New(s, cfg)
	if err := tm.Start(context.Background(), readyHost{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tm.Stop)
	return tm
}

var _ = url.Values{}
