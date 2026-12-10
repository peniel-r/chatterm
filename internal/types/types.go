package types

import "time"

// ChatRef identifies a chat and carries what is needed to create its entry.
type ChatRef struct {
	// ID is the namespaced chat ID, "<provider>:<native ID>" (see package provider).
	ID string
	// Handle is the short native identifier shown while the chat has no name:
	// a phone number, a username.
	Handle  string
	IsGroup bool
}

// ChatItem is a sidebar entry representing one conversation.
type ChatItem struct {
	ChatRef
	Name     string
	LastMsg  string
	LastTime time.Time
	Unread   int
	// PinnedAt is when the chat was pinned; zero if it is not pinned.
	PinnedAt time.Time
}

// Pinned reports whether the chat is pinned.
func (c ChatItem) Pinned() bool {
	return !c.PinnedAt.IsZero()
}

// Message is a single chat message stored in memory.
type Message struct {
	ID        string
	Sender    string
	SenderID  string // the sender's native ID ("" if unknown)
	Content   string // current content (latest edit)
	Timestamp time.Time
	FromMe    bool
	ImagePath string // path to cached image file (empty if not an image)

	// Deleted is set when the sender revoked the message. The message is kept
	// in the history and rendered as deleted instead of being removed.
	Deleted   bool
	DeletedAt time.Time

	// EditedAt is when Content was last replaced by an edit (zero if never edited).
	EditedAt time.Time
	// Edits holds the previous versions of the message, oldest first.
	Edits []MessageVersion

	// Quote is the message this one replies to, as "Sender: text" ("" if none).
	Quote string
	// Reactions maps who reacted ("me" or a sender JID) to their emoji. It is
	// never modified in place: a change replaces the map.
	Reactions map[string]string
}

// MessageVersion is one historic version of an edited message.
type MessageVersion struct {
	Content   string
	Timestamp time.Time // when this version was written
}

// VersionTime returns when the current content was written.
func (m Message) VersionTime() time.Time {
	if !m.EditedAt.IsZero() {
		return m.EditedAt
	}
	return m.Timestamp
}

// IsPlaceholder reports whether the message is a stand-in created for a revoke
// whose original content was never received.
func (m Message) IsPlaceholder() bool {
	return m.Content == "" && m.ImagePath == ""
}
