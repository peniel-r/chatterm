// Package provider defines what a chat service (WhatsApp, and later Discord,
// Teams, ...) must offer to be shown in the TUI, and the namespaced chat IDs
// that keep chats of different services apart.
//
// A chat is identified everywhere above the provider (state, database, IPC,
// frontends) by its key "<provider ID>:<native ID>", for example
// "wa:491701234567@s.whatsapp.net". Only the provider that owns a key looks
// inside the native part.
package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/peniel-r/chatterm/internal/types"
)

// WhatsApp is the ID of the WhatsApp provider.
const WhatsApp = "wa"

// Key returns the namespaced chat ID of a native chat ID.
func Key(providerID, native string) string {
	return providerID + ":" + native
}

// Split is the inverse of Key. ok is false if key has no provider part.
func Split(key string) (providerID, native string, ok bool) {
	return strings.Cut(key, ":")
}

// Capabilities says which features a service supports, so the frontend can
// offer only those and the server can refuse the rest.
type Capabilities struct {
	Reply        bool `json:"reply"`
	React        bool `json:"react"`
	Edit         bool `json:"edit"`
	Files        bool `json:"files"`
	ReadReceipts bool `json:"read_receipts"`
	Pin          bool `json:"pin"`
}

// Host is what the backend offers a provider while it starts.
type Host interface {
	// WaitClient blocks until a frontend is connected. A provider that pairs
	// by showing a QR code waits for it, so the code has somewhere to show.
	WaitClient()
}

// Provider is one chat service. Methods that act on a chat take its native
// ID, without the provider prefix.
type Provider interface {
	// ID is the short prefix of the provider's chat keys, such as "wa".
	ID() string
	// Name is the service's display name, such as "WhatsApp".
	Name() string
	// Tag is one or two letters that mark the service's chats in the chat
	// list when there are several services, such as "W".
	Tag() string
	Capabilities() Capabilities
	// PairingHelp tells the user what to do with the QR code the provider
	// shows while it is not linked yet.
	PairingHelp() string

	// Start connects, pairing first if the provider has no session, and loads
	// the chat list. It returns once the provider is up, or with the error
	// that stops it from coming up.
	Start(ctx context.Context, host Host) error
	// Stop disconnects.
	Stop()
	// LoggedOut is closed when the service ends the session. The provider
	// pairs again on its next Start.
	LoggedOut() <-chan struct{}

	// DisplayName is the name shown for a chat in the list. A provider knows
	// how to label chats that have no name yet.
	DisplayName(c types.ChatItem) string
	// SenderName is the name to show for the sender of m in a group chat, or
	// "" to keep m.Sender.
	SenderName(m types.Message) string

	// SendMessage sends text, quoting replyTo if it is not nil.
	SendMessage(chat, text string, replyTo *types.Message) error
	SendReaction(chat string, target types.Message, emoji string) error
	SendEdit(chat string, target types.Message, text string) error
	SendFile(chat, path string) error
	// MarkRead reports that the n newest incoming messages of a chat were read.
	// It never blocks.
	MarkRead(chat string, n int)
}

// Registry holds the providers of a running backend.
type Registry struct {
	byID  map[string]Provider
	order []string
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{byID: map[string]Provider{}}
}

// Register adds p. It panics if p's ID is empty, contains ':' or is taken:
// that is a programming error, not a runtime condition.
func (r *Registry) Register(p Provider) {
	id := p.ID()
	if id == "" || strings.Contains(id, ":") {
		panic(fmt.Sprintf("provider: invalid ID %q", id))
	}
	if _, dup := r.byID[id]; dup {
		panic(fmt.Sprintf("provider: duplicate ID %q", id))
	}
	r.byID[id] = p
	r.order = append(r.order, id)
}

// All returns the providers in registration order.
func (r *Registry) All() []Provider {
	out := make([]Provider, len(r.order))
	for i, id := range r.order {
		out[i] = r.byID[id]
	}
	return out
}

// Get returns the provider with the given ID.
func (r *Registry) Get(id string) (Provider, bool) {
	p, ok := r.byID[id]
	return p, ok
}

// ForChat returns the provider that owns a chat key and the chat's native ID.
func (r *Registry) ForChat(key string) (p Provider, native string, err error) {
	id, native, ok := Split(key)
	if !ok {
		return nil, "", fmt.Errorf("chat ID %q has no provider prefix", key)
	}
	p, ok = r.byID[id]
	if !ok {
		return nil, "", fmt.Errorf("no provider %q for chat %q", id, key)
	}
	return p, native, nil
}
