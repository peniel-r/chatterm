package client

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/skip2/go-qrcode"
	"go.mau.fi/whatsmeow/types"

	"github.com/peniel-r/chatterm/internal/state"
	apptypes "github.com/peniel-r/chatterm/internal/types"
)

// loadChats fills the chat list from the database, contacts and joined
// groups. Chats already created by events are kept and only enriched.
func loadChats(w *WhatsApp, ctx context.Context) error {
	w.s.Logger.Info("Loading chat list...")

	// 1. Persisted chats (have last-message info).
	for _, c := range w.s.DB.LoadChats() {
		w.s.MergeChat(c)
	}
	setupSelfChat(w)
	mergeLIDChats(w)

	// 2. Contacts (may have better names).
	contacts, err := w.wa.Store.Contacts.GetAllContacts(ctx)
	if err != nil {
		w.s.Logger.Warning("Failed to load contacts: " + err.Error())
	}
	for jid, info := range contacts {
		name := firstNonEmpty(info.FullName, info.PushName, info.BusinessName)
		jid = canonicalJID(w, jid)
		w.s.MergeChat(apptypes.ChatItem{ChatRef: chatRef(jid), Name: name})
	}

	// 3. Joined groups.
	groups, groupErr := w.wa.GetJoinedGroups(ctx)
	if groupErr != nil {
		w.s.Logger.Warning("Failed to load groups: " + groupErr.Error())
	}
	for _, g := range groups {
		w.s.MergeChat(apptypes.ChatItem{ChatRef: chatRef(g.JID), Name: g.Name})
	}

	// Prefer the name saved in the address book for direct chats, and persist
	// it so stale phone-number entries get corrected for subsequent starts.
	for _, c := range w.s.ChatList() {
		if c.IsGroup {
			continue
		}
		if name := resolveContactName(w, ctx, jidOf(c.ID)); name != "" && name != c.Name && !state.IsNumeric(name) {
			w.s.SetChatName(c.ID, name)
		}
	}

	applyStoredPins(w, ctx)

	w.s.Logger.Info(fmt.Sprintf("Loaded %d chats", len(w.s.ChatList())))
	if groupErr != nil {
		return groupErr
	}
	return err
}

// applyStoredPins applies the pin state whatsmeow saved from earlier app state
// syncs. A chat may have been stored under its LID, so both IDs are checked.
func applyStoredPins(w *WhatsApp, ctx context.Context) {
	if w.wa == nil || w.wa.Store == nil || w.wa.Store.ChatSettings == nil {
		return
	}
	for _, c := range w.s.ChatList() {
		jid := jidOf(c.ID)
		ids := []types.JID{jid}
		if jid.Server == types.DefaultUserServer && w.wa.Store.LIDs != nil {
			if lid, err := w.wa.Store.LIDs.GetLIDForPN(ctx, jid); err == nil && !lid.IsEmpty() {
				ids = append(ids, lid)
			}
		}
		found, pinned := false, false
		for _, id := range ids {
			settings, err := w.wa.Store.ChatSettings.GetChatSettings(ctx, id)
			if err == nil && settings.Found {
				found = true
				pinned = pinned || settings.Pinned
			}
		}
		if found {
			w.s.SetPinned(c.ChatRef, pinned, time.Time{})
		}
	}
}

// setupSelfChat adds the "message yourself" chat with the user's own number.
func setupSelfChat(w *WhatsApp) {
	if w.wa == nil || w.wa.Store == nil || w.wa.Store.ID == nil {
		return
	}
	name := "You"
	if pn := w.wa.Store.PushName; pn != "" {
		name = pn + " (You)"
	}
	w.s.SetSelfChat(chatRef(w.wa.Store.ID.ToNonAD()), name)
}

// resolveContactName tries multiple sources to find a human-readable name for a JID.
func resolveContactName(w *WhatsApp, ctx context.Context, jid types.JID) string {
	if w.wa != nil && w.wa.Store != nil && w.wa.Store.Contacts != nil {
		if info, err := w.wa.Store.Contacts.GetContact(ctx, jid); err == nil {
			if name := firstNonEmpty(info.FullName, info.PushName, info.BusinessName); name != "" {
				return name
			}
		}
	}
	// Fall back to the sender name of the most recent incoming message.
	if name := w.s.DB.ResolveNameFromMessages(chatKey(jid)); !state.IsNumeric(name) {
		return name
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// QRText renders a pairing code as a QR code made of text, or returns the
// code itself if that fails.
func QRText(code string) string {
	q, err := qrcode.New(code, qrcode.Medium)
	if err != nil {
		return code
	}
	return q.ToSmallString(false)
}
