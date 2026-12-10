package client

import (
	"context"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

)

// canonicalJID returns the JID a chat is stored under. WhatsApp addresses
// people either by phone number or by an anonymous LID ("…@lid"); contact
// names are stored by phone number, so LIDs are mapped to their phone number
// whenever whatsmeow knows it. This keeps one chat per person.
func canonicalJID(w *WhatsApp, jid types.JID) types.JID {
	jid = jid.ToNonAD()
	if jid.Server != types.HiddenUserServer || w.wa == nil || w.wa.Store == nil || w.wa.Store.LIDs == nil {
		return jid
	}
	pn, err := w.wa.Store.LIDs.GetPNForLID(context.Background(), jid)
	if err != nil || pn.IsEmpty() {
		return jid
	}
	return pn.ToNonAD()
}

// withCanonicalChat returns evt with its chat JID canonicalized. The event is
// copied rather than modified, since other handlers receive the same pointer.
func withCanonicalChat(w *WhatsApp, evt *events.Message) *events.Message {
	chat := canonicalJID(w, evt.Info.Chat)
	if chat == evt.Info.Chat {
		return evt
	}
	cp := *evt
	cp.Info.Chat = chat
	return &cp
}

// mergeLIDChats merges every LID chat whose phone number has become known into
// the phone-number chat of the same person.
func mergeLIDChats(w *WhatsApp) {
	for _, c := range w.s.ChatList() {
		jid := jidOf(c.ID)
		if jid.Server != types.HiddenUserServer {
			continue
		}
		if pn := canonicalJID(w, jid); pn != jid {
			w.s.Logger.Info("Merging chat " + jid.String() + " into " + pn.String())
			w.s.MergeChatInto(c.ID, chatRef(pn))
		}
	}
}
