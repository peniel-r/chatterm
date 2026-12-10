package client

import (
	"context"
	"testing"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	watypes "go.mau.fi/whatsmeow/types"

	"github.com/peniel-r/chatterm/internal/state"
)

// fakeContacts serves saved names; other ContactStore methods are unused.
type fakeContacts struct {
	store.ContactStore
	names map[watypes.JID]string
}

func (f fakeContacts) GetContact(_ context.Context, jid watypes.JID) (watypes.ContactInfo, error) {
	name, ok := f.names[jid]
	return watypes.ContactInfo{Found: ok, FullName: name, PushName: "push"}, nil
}

func TestContactNameUsesSavedName(t *testing.T) {
	bob := watypes.NewJID("4915112345678", watypes.DefaultUserServer)
	contacts := fakeContacts{names: map[watypes.JID]string{bob: "Bob Work"}}
	w := New(state.New(nil, testLogger), &whatsmeow.Client{Store: &store.Device{Contacts: contacts}})

	if got := w.contactName(bob); got != "Bob Work" {
		t.Errorf("saved contact: got %q, want %q", got, "Bob Work")
	}
	if got := w.contactName(watypes.NewJID("4900", watypes.DefaultUserServer)); got != "" {
		t.Errorf("unsaved contact should give no name (push name is the fallback), got %q", got)
	}

	contacts.names[bob] = "Bob Private"
	w.forgetContactNames()
	if got := w.contactName(bob); got != "Bob Private" {
		t.Errorf("after rename: got %q, want %q", got, "Bob Private")
	}
}
