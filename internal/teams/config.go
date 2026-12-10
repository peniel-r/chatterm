// Package teams is the Microsoft Teams provider. It talks to Microsoft Graph
// with a delegated token from the device code flow, so it works for a work or
// school account without a public endpoint: new messages are found by polling.
//
// It needs an Entra app registration (a public client with "Allow public
// client flows" on) whose client ID is given in CHATTERM_TEAMS_CLIENT_ID.
package teams

import (
	"net/http"
	"os"
	"time"
)

// Config tells the provider which app to sign in with and where to talk.
type Config struct {
	// ClientID is the Entra app registration's application (client) ID.
	ClientID string
	// Tenant is the tenant to sign in to: an ID, a domain, or "organizations"
	// (the default) for any work or school account.
	Tenant string

	// The fields below have defaults; tests change them.
	LoginURL       string        // https://login.microsoftonline.com
	GraphURL       string        // https://graph.microsoft.com/v1.0
	TokenFile      string        // teams-token.json, in the current folder
	PollInterval   time.Duration // between looks for new messages (6s)
	DeviceInterval time.Duration // overrides the interval the login server asks for
	HTTP           *http.Client
}

// scopes are the delegated permissions the provider asks for: read and write
// the user's chats and send messages, which also covers editing and reactions.
const scopes = "offline_access User.Read Chat.ReadWrite ChatMessage.Send"

// ConfigFromEnv reads the configuration from CHATTERM_TEAMS_CLIENT_ID and
// CHATTERM_TEAMS_TENANT. ok is false without a client ID: Teams is then off.
func ConfigFromEnv() (cfg Config, ok bool) {
	cfg.ClientID = os.Getenv("CHATTERM_TEAMS_CLIENT_ID")
	cfg.Tenant = os.Getenv("CHATTERM_TEAMS_TENANT")
	return cfg, cfg.ClientID != ""
}

// withDefaults fills in what was left empty.
func (c Config) withDefaults() Config {
	if c.Tenant == "" {
		c.Tenant = "organizations"
	}
	if c.LoginURL == "" {
		c.LoginURL = "https://login.microsoftonline.com"
	}
	if c.GraphURL == "" {
		c.GraphURL = "https://graph.microsoft.com/v1.0"
	}
	if c.TokenFile == "" {
		c.TokenFile = "teams-token.json"
	}
	if c.PollInterval == 0 {
		c.PollInterval = 6 * time.Second
	}
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: 30 * time.Second}
	}
	return c
}
