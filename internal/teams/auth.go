package teams

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// errNoSession: there is no token yet, the user has to sign in.
var errNoSession = errors.New("not signed in")

// errSessionEnded: Microsoft no longer accepts the refresh token (revoked,
// expired, password changed, ...). The user has to sign in again.
var errSessionEnded = errors.New("the Microsoft session ended")

// errDeclined: the user declined the sign-in.
var errDeclined = errors.New("sign-in was declined")

// oauthError is an error answer of the login server.
type oauthError struct {
	Status      int
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

func (e *oauthError) Error() string {
	return fmt.Sprintf("login server: %s (%d): %s", e.Code, e.Status, firstLine(e.Description))
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// tokens is what the sign-in gives, and what is kept in the token file.
type tokens struct {
	Access  string    `json:"access_token"`
	Refresh string    `json:"refresh_token"`
	Expires time.Time `json:"expires_at"`
}

// deviceCode is the login server's answer to a device code request.
type deviceCode struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

// authenticator signs in, keeps the tokens (in memory and in the token file)
// and hands out a valid access token.
type authenticator struct {
	cfg Config

	mu  sync.Mutex
	tok tokens
}

func newAuthenticator(cfg Config) *authenticator {
	return &authenticator{cfg: cfg}
}

// post sends a form to the login server and decodes the answer.
func (a *authenticator) post(ctx context.Context, endpoint string, form url.Values, out any) error {
	u := fmt.Sprintf("%s/%s/oauth2/v2.0/%s", a.cfg.LoginURL, url.PathEscape(a.cfg.Tenant), endpoint)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := a.cfg.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		e := &oauthError{Status: resp.StatusCode}
		if json.NewDecoder(resp.Body).Decode(e) != nil || e.Code == "" {
			e.Code = http.StatusText(resp.StatusCode)
		}
		return e
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// requestDeviceCode asks for a code the user enters in a browser.
func (a *authenticator) requestDeviceCode(ctx context.Context) (deviceCode, error) {
	var dc deviceCode
	err := a.post(ctx, "devicecode", url.Values{"client_id": {a.cfg.ClientID}, "scope": {scopes}}, &dc)
	if err == nil && (dc.DeviceCode == "" || dc.UserCode == "") {
		err = errors.New("login server sent no device code")
	}
	return dc, err
}

type tokenResponse struct {
	Access    string `json:"access_token"`
	Refresh   string `json:"refresh_token"`
	ExpiresIn int    `json:"expires_in"`
}

// apply stores a token answer.
func (a *authenticator) apply(r tokenResponse) error {
	if r.Access == "" {
		return errors.New("login server sent no access token")
	}
	a.tok.Access = r.Access
	if r.Refresh != "" {
		a.tok.Refresh = r.Refresh // a refresh answer may leave it out: keep the old one
	}
	a.tok.Expires = time.Now().Add(time.Duration(r.ExpiresIn) * time.Second)
	return a.save()
}

// login shows the user a code (through show) and waits until they have
// entered it. A code that ran out is replaced by a new one.
func (a *authenticator) login(ctx context.Context, show func(deviceCode)) error {
	for {
		dc, err := a.requestDeviceCode(ctx)
		if err != nil {
			return err
		}
		show(dc)
		err = a.waitForCode(ctx, dc)
		if !errors.Is(err, errCodeExpired) {
			return err
		}
	}
}

var errCodeExpired = errors.New("sign-in code expired")

// waitForCode polls the login server until the code was entered.
func (a *authenticator) waitForCode(ctx context.Context, dc deviceCode) error {
	interval := time.Duration(dc.Interval) * time.Second
	if a.cfg.DeviceInterval > 0 {
		interval = a.cfg.DeviceInterval
	} else if interval <= 0 {
		interval = 5 * time.Second
	}
	deadline := time.Now().Add(time.Duration(dc.ExpiresIn) * time.Second)
	for {
		select {
		case <-time.After(interval):
		case <-ctx.Done():
			return ctx.Err()
		}
		if dc.ExpiresIn > 0 && time.Now().After(deadline) {
			return errCodeExpired
		}
		var tr tokenResponse
		err := a.post(ctx, "token", url.Values{
			"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
			"client_id":   {a.cfg.ClientID},
			"device_code": {dc.DeviceCode},
		}, &tr)
		var oe *oauthError
		switch {
		case err == nil:
			a.mu.Lock()
			defer a.mu.Unlock()
			return a.apply(tr)
		case !errors.As(err, &oe):
			return err
		case oe.Code == "authorization_pending":
		case oe.Code == "slow_down":
			interval += 5 * time.Second
		case oe.Code == "expired_token":
			return errCodeExpired
		case oe.Code == "authorization_declined":
			return errDeclined
		default:
			return err
		}
	}
}

// access returns an access token that is valid for a while, refreshing it if
// needed.
func (a *authenticator) access(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tok.Access == "" && a.tok.Refresh == "" {
		return "", errNoSession
	}
	if a.tok.Access != "" && time.Until(a.tok.Expires) > 2*time.Minute {
		return a.tok.Access, nil
	}
	return a.refreshLocked(ctx)
}

// refresh gets a new access token even if the current one looks valid (Graph
// refused it).
func (a *authenticator) refresh(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.refreshLocked(ctx)
}

func (a *authenticator) refreshLocked(ctx context.Context) (string, error) {
	if a.tok.Refresh == "" {
		return "", errSessionEnded
	}
	var tr tokenResponse
	err := a.post(ctx, "token", url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {a.cfg.ClientID},
		"refresh_token": {a.tok.Refresh},
		"scope":         {scopes},
	}, &tr)
	var oe *oauthError
	switch {
	case err == nil:
		if err := a.apply(tr); err != nil {
			return "", err
		}
		return a.tok.Access, nil
	case errors.As(err, &oe) && (oe.Code == "invalid_grant" || oe.Code == "interaction_required"):
		return "", errSessionEnded
	}
	return "", err // network trouble or a server error: try again later
}

// load reads the token file. ok is false if there is none, or it is unusable.
func (a *authenticator) load() (ok bool) {
	b, err := os.ReadFile(a.cfg.TokenFile)
	if err != nil {
		return false
	}
	var t tokens
	if json.Unmarshal(b, &t) != nil || t.Refresh == "" {
		return false
	}
	a.mu.Lock()
	a.tok = t
	a.mu.Unlock()
	return true
}

// save writes the token file, readable by this user only. Caller holds mu.
func (a *authenticator) save() error {
	b, err := json.Marshal(a.tok)
	if err != nil {
		return err
	}
	tmp := a.cfg.TokenFile + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, a.cfg.TokenFile)
}

// clear forgets the session: the tokens and the token file.
func (a *authenticator) clear() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tok = tokens{}
	os.Remove(a.cfg.TokenFile)
}

// tenantID reads the tenant out of an access token. The token is the user's
// own and was just received over TLS, so its claims are not verified here.
func tenantID(accessToken string) string {
	parts := strings.Split(accessToken, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Tid string `json:"tid"`
	}
	json.Unmarshal(payload, &claims) //nolint:errcheck // no claim, no tenant
	return claims.Tid
}
