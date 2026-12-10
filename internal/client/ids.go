package client

import (
	"go.mau.fi/whatsmeow/types"

	"github.com/peniel-r/chatterm/internal/provider"
	apptypes "github.com/peniel-r/chatterm/internal/types"
)

// chatKey is the namespaced chat ID the state, database and frontends know a
// WhatsApp chat by.
func chatKey(jid types.JID) string {
	return provider.Key(provider.WhatsApp, jid.String())
}

// chatRef describes the chat of jid, enough to create its entry.
func chatRef(jid types.JID) apptypes.ChatRef {
	return apptypes.ChatRef{ID: chatKey(jid), Handle: jid.User, IsGroup: jid.Server == types.GroupServer}
}

// jidOf is the WhatsApp JID of a chat key. It is the empty JID if key is not a
// WhatsApp chat key.
func jidOf(key string) types.JID {
	id, native, ok := provider.Split(key)
	if !ok || id != provider.WhatsApp {
		return types.EmptyJID
	}
	jid, err := types.ParseJID(native)
	if err != nil {
		return types.EmptyJID
	}
	return jid
}

// senderID is how a message stores its sender: the JID as text, "" if unknown.
func senderID(jid types.JID) string {
	if jid.IsEmpty() {
		return ""
	}
	return jid.String()
}

// senderJID is the inverse of senderID.
func senderJID(id string) types.JID {
	jid, _ := types.ParseJID(id)
	return jid
}
