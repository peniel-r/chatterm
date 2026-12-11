package teams

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/peniel-r/chatterm/internal/provider"
	"github.com/peniel-r/chatterm/internal/state"
	"github.com/peniel-r/chatterm/internal/types"
)

const (
	// backfillChats is how many of the most recent chats get their messages
	// loaded at startup; the others load when something new happens in them.
	backfillChats = 40
	// hotChats is how many of the most recent chats are checked for edits,
	// deletions and reactions on every poll: Graph moves a chat's preview only
	// for new messages.
	hotChats = 5
)

// Teams is the Microsoft Teams provider.
type Teams struct {
	s   *state.AppState
	cfg Config
	au  *authenticator
	g   *graph

	meMu sync.RWMutex
	me   struct{ id, name, tenant string }

	mu    sync.Mutex
	chats map[string]*chatState // by Graph chat ID
	order []string              // chat IDs, most recently active first

	loggedOut     chan struct{}
	loggedOutOnce sync.Once

	runMu  sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// chatState is what the provider remembers about a chat between polls.
type chatState struct {
	ref       types.ChatRef
	name      string
	previewID string    // the last message the chat list showed
	since     time.Time // newest lastModifiedDateTime applied
	loaded    bool      // messages were fetched at least once
	lastRead  time.Time // when the user last read the chat, as Graph says
}

var _ provider.Provider = (*Teams)(nil)

// New returns the Teams provider.
func New(s *state.AppState, cfg Config) *Teams {
	cfg = cfg.withDefaults()
	au := newAuthenticator(cfg)
	return &Teams{
		s: s, cfg: cfg, au: au,
		g:         &graph{base: cfg.GraphURL, http: cfg.HTTP, auth: au},
		chats:     map[string]*chatState{},
		loggedOut: make(chan struct{}),
	}
}

func (t *Teams) ID() string   { return "teams" }
func (t *Teams) Name() string { return "Teams" }
func (t *Teams) Tag() string  { return "T" }

func (t *Teams) Capabilities() provider.Capabilities {
	return provider.Capabilities{Reply: true, React: true, Edit: true, ReadReceipts: true}
}

func (t *Teams) PairingHelp() string {
	return "Sign in to Microsoft: open this address in any browser and enter the code."
}

func (t *Teams) LoggedOut() <-chan struct{} { return t.loggedOut }

func (t *Teams) DisplayName(c types.ChatItem) string {
	if c.Name == "" {
		return "Unnamed chat"
	}
	return c.Name
}

// SenderName: messages keep the display name they arrived with.
func (t *Teams) SenderName(types.Message) string { return "" }

func (t *Teams) key(chatID string) string { return provider.Key(t.ID(), chatID) }

func (t *Teams) userID() string {
	t.meMu.RLock()
	defer t.meMu.RUnlock()
	return t.me.id
}

// ── Lifecycle ─────────────────────────────────────────────────────────────────

// Start signs in (asking the user to enter a code if there is no saved
// session), loads the chat list and starts polling for new messages.
func (t *Teams) Start(ctx context.Context, host provider.Host) error {
	needLogin := !t.au.load()
	if !needLogin {
		switch err := t.identify(ctx); {
		case err == nil:
		case errors.Is(err, errSessionEnded):
			t.s.Logger.Warning("Teams: the saved session is no longer valid, signing in again")
			t.au.clear()
			needLogin = true
		default:
			return err
		}
	}
	if needLogin {
		if err := t.signIn(ctx, host); err != nil {
			return err
		}
		if err := t.identify(ctx); err != nil {
			return err
		}
	}
	t.s.Logger.Info("Teams: signed in as " + t.me.name)
	t.s.SetConnected(t.ID(), true)

	if _, err := t.syncChats(ctx, true); err != nil {
		return t.firstSyncError(err)
	}
	t.s.Notify()

	runCtx, cancel := context.WithCancel(ctx)
	t.runMu.Lock()
	t.cancel, t.done = cancel, make(chan struct{})
	done := t.done
	t.runMu.Unlock()
	go func() {
		defer close(done)
		t.run(runCtx)
	}()
	return nil
}

// firstSyncError turns an error of the first chat load into the error Start
// returns. Losing the session ends it like a logout would.
func (t *Teams) firstSyncError(err error) error {
	if errors.Is(err, errSessionEnded) || errors.Is(err, errUnauthorized) {
		t.endSession()
	}
	return fmt.Errorf("loading Teams chats: %w", err)
}

// Stop stops polling.
func (t *Teams) Stop() {
	t.runMu.Lock()
	cancel, done := t.cancel, t.done
	t.runMu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// signIn shows the user a device code and waits until it was entered.
func (t *Teams) signIn(ctx context.Context, host provider.Host) error {
	t.s.Logger.Info("Teams: no session: waiting for a frontend to show the sign-in code...")
	host.WaitClient()
	defer t.s.SetQR(t.ID(), "")
	return t.au.login(ctx, func(dc deviceCode) {
		t.s.Logger.Info("Teams: waiting for the code " + dc.UserCode + " to be entered at " + dc.VerificationURI)
		t.s.SetQR(t.ID(), dc.VerificationURI+"\n\nCode:  "+dc.UserCode)
	})
}

// identify finds out who is signed in.
func (t *Teams) identify(ctx context.Context) error {
	var me identity
	if err := t.g.do(ctx, http.MethodGet, "/me"+query("$select", "id,displayName"), nil, &me); err != nil {
		return err
	}
	token, err := t.au.access(ctx)
	if err != nil {
		return err
	}
	t.meMu.Lock()
	t.me.id, t.me.name, t.me.tenant = me.ID, me.DisplayName, tenantID(token)
	t.meMu.Unlock()
	return nil
}

// endSession records that the session is over: Microsoft no longer accepts
// the saved sign-in. The token file goes, so the next start signs in again.
func (t *Teams) endSession() {
	t.s.Logger.Warning("Teams: the session ended")
	t.au.clear()
	t.s.SetLoggedOut(t.ID())
	t.loggedOutOnce.Do(func() { close(t.loggedOut) })
}

// ── Polling ───────────────────────────────────────────────────────────────────

func (t *Teams) run(ctx context.Context) {
	if t.backfill(ctx) {
		return
	}
	tick := time.NewTicker(t.cfg.PollInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if t.poll(ctx) {
				return
			}
		}
	}
}

// failed handles an error of a poll. It reports whether polling must stop:
// the session is gone. Other errors count as "offline" until a request works.
func (t *Teams) failed(ctx context.Context, err error) (stop bool) {
	switch {
	case err == nil:
		if !t.s.Status(t.ID()).Connected {
			t.s.SetConnected(t.ID(), true)
		}
	case ctx.Err() != nil:
		return true
	case errors.Is(err, errSessionEnded) || errors.Is(err, errUnauthorized):
		t.endSession()
		return true
	default:
		t.s.Logger.Warning("Teams: " + err.Error())
		if t.s.Status(t.ID()).Connected {
			t.s.SetConnected(t.ID(), false)
		}
	}
	return false
}

// backfill loads the messages of the most recent chats. It reports whether
// polling must stop.
func (t *Teams) backfill(ctx context.Context) (stop bool) {
	t.mu.Lock()
	ids := slices.Clone(t.order[:min(backfillChats, len(t.order))])
	t.mu.Unlock()
	for _, id := range ids {
		if err := t.refreshChat(ctx, id); err != nil {
			return t.failed(ctx, err)
		}
		t.failed(ctx, nil)
	}
	return false
}

// poll looks for what is new. It reports whether polling must stop. A failed
// poll is skipped: the next one tries again.
func (t *Teams) poll(ctx context.Context) (stop bool) {
	changed, err := t.syncChats(ctx, false)
	if err != nil {
		return t.failed(ctx, err)
	}
	t.mu.Lock()
	hot := slices.Clone(t.order[:min(hotChats, len(t.order))])
	t.mu.Unlock()
	for _, id := range hot {
		if !slices.Contains(changed, id) {
			changed = append(changed, id)
		}
	}
	for _, id := range changed {
		if err := t.refreshChat(ctx, id); err != nil {
			return t.failed(ctx, err)
		}
	}
	t.failed(ctx, nil)
	return false
}

// chatState returns the state of a chat, creating it. Caller holds mu.
func (t *Teams) chatStateLocked(id string) *chatState {
	cs, ok := t.chats[id]
	if !ok {
		cs = &chatState{}
		t.chats[id] = cs
	}
	return cs
}

// syncChats reads the chat list into the app state. It returns the IDs of the
// chats whose newest message is not the one seen before. first loads more pages.
func (t *Teams) syncChats(ctx context.Context, first bool) (changed []string, err error) {
	pages := 1
	if first {
		pages = 4
	}
	list, err := list[chat](ctx, t.g, "/me/chats"+query(
		"$expand", "members,lastMessagePreview",
		"$orderby", "lastMessagePreview/createdDateTime desc",
		"$top", "50"), pages)
	if err != nil && len(list) == 0 {
		return nil, err
	}
	me := t.userID()

	type upd struct {
		ref  types.ChatRef
		name string
		last string
		at   time.Time
		id   string
		prev string
	}
	var updates []upd
	var order []string
	for _, c := range list {
		if c.Viewpoint.IsHidden || c.ID == "" {
			continue
		}
		u := upd{ref: refOf(c, me, t.ID()), name: chatName(c, me), id: c.ID}
		if p := c.LastMessagePreview; p != nil {
			u.prev = p.ID
			u.at = p.CreatedDateTime // a deleted or system message still orders the chat
			if !p.IsDeleted && p.MessageType != "systemEventMessage" {
				u.last = oneLine(bodyText(p.Body))
			}
		}
		updates = append(updates, u)
		order = append(order, c.ID)
		t.mu.Lock()
		cs := t.chatStateLocked(c.ID)
		cs.ref = u.ref
		cs.lastRead = c.Viewpoint.LastMessageReadDateTime
		if u.prev != cs.previewID {
			cs.previewID = u.prev
			changed = append(changed, c.ID)
		}
		t.mu.Unlock()
	}
	for _, u := range updates {
		t.s.UpdateChat(state.ChatUpdate{Ref: u.ref, Name: u.name, LastMsg: u.last, LastTime: u.at})
		t.mu.Lock()
		cs := t.chats[u.id]
		rename := u.name != "" && u.name != cs.name
		cs.name = u.name
		t.mu.Unlock()
		if rename { // UpdateChat keeps a real name; a renamed topic must replace it
			t.s.SetChatName(u.ref.ID, u.name)
		}
	}
	t.mu.Lock()
	t.order = order
	t.mu.Unlock()
	if len(updates) > 0 {
		t.s.Notify()
	}
	return changed, err
}

// refOf describes a chat for the app state.
func refOf(c chat, me, providerID string) types.ChatRef {
	ref := types.ChatRef{ID: provider.Key(providerID, c.ID), IsGroup: c.ChatType != "oneOnOne"}
	if !ref.IsGroup {
		for _, m := range c.Members {
			if m.UserID != me {
				ref.Handle = m.Email
				break
			}
		}
	}
	return ref
}

// oneLine is text on a single line, for the chat list.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// refreshChat reads the messages of a chat that changed since the last look
// into the app state: new messages, edits, deletions and reactions.
func (t *Teams) refreshChat(ctx context.Context, chatID string) error {
	t.mu.Lock()
	cs := t.chatStateLocked(chatID)
	since, loaded, lastRead, ref := cs.since, cs.loaded, cs.lastRead, cs.ref
	t.mu.Unlock()
	if ref.ID == "" {
		return nil // not in the chat list (yet)
	}

	q := query("$top", "50", "$orderby", "lastModifiedDateTime desc")
	pages := 2
	if !since.IsZero() {
		// One millisecond back: the filter is exclusive, and re-reading the last message is harmless.
		q = query("$top", "50", "$orderby", "lastModifiedDateTime desc",
			"$filter", "lastModifiedDateTime gt "+graphTime(since.Add(-time.Millisecond)))
		pages = 5
	}
	msgs, err := list[chatMessage](ctx, t.g, "/chats/"+url.PathEscape(chatID)+"/messages"+q, pages)
	if len(msgs) == 0 {
		if err == nil && !loaded {
			t.mu.Lock()
			t.chats[chatID].loaded = true
			t.mu.Unlock()
		}
		return err
	}

	me := t.userID()
	known := map[string]types.Message{}
	for _, m := range t.s.Messages(ref.ID) {
		known[m.ID] = m
	}
	newest := since
	unread := 0
	changed := false
	for _, m := range slices.Backward(msgs) { // oldest first, so a deletion follows its message
		if m.LastModifiedDateTime.After(newest) {
			newest = m.LastModifiedDateTime
		}
		c, ok := convert(m, me)
		if !ok {
			continue
		}
		old, exists := known[m.ID]
		switch {
		case c.deleted:
			changed = t.s.RevokeMessage(ref.ID, c.msg, deletedAt(m)) || changed
			continue
		case !exists:
			c.msg.Reactions = c.reactions
			t.s.AddMessage(ref.ID, c.msg)
			changed = true
			if !c.msg.FromMe && (loaded || m.CreatedDateTime.After(lastRead)) {
				unread++
			}
			continue
		case old.Content != c.msg.Content && !old.Deleted:
			at := m.LastModifiedDateTime
			if m.LastEditedDateTime != nil {
				at = *m.LastEditedDateTime
			}
			changed = t.s.EditMessage(ref.ID, m.ID, c.msg.Content, at) || changed
		}
		changed = t.syncReactions(ref.ID, m.ID, old.Reactions, c.reactions) || changed
	}
	if unread > 0 {
		t.s.UpdateChat(state.ChatUpdate{Ref: ref, Unread: unread})
	}

	t.mu.Lock()
	cs = t.chats[chatID]
	cs.loaded = true
	if newest.After(cs.since) {
		cs.since = newest
	}
	t.mu.Unlock()
	if changed || unread > 0 {
		t.s.Notify()
	}
	return err
}

func deletedAt(m chatMessage) time.Time {
	if m.DeletedDateTime != nil {
		return *m.DeletedDateTime
	}
	return m.LastModifiedDateTime
}

// syncReactions makes the stored reactions of a message equal to now. It
// reports whether anything changed.
func (t *Teams) syncReactions(chatKey, msgID string, stored, now map[string]string) (changed bool) {
	for who, emoji := range now {
		if stored[who] != emoji {
			changed = t.s.SetReaction(chatKey, msgID, who, emoji) || changed
		}
	}
	for who := range stored {
		if _, still := now[who]; !still {
			changed = t.s.SetReaction(chatKey, msgID, who, "") || changed
		}
	}
	return changed
}

// ── Actions ───────────────────────────────────────────────────────────────────

func chatPath(chat string) string { return "/chats/" + url.PathEscape(chat) }

// sentMessage is the part of Graph's answer to a send that is needed.
type sentMessage struct {
	ID              string    `json:"id"`
	CreatedDateTime time.Time `json:"createdDateTime"`
}

func (t *Teams) SendMessage(chat, text string, replyTo *types.Message) error {
	ctx := context.Background()
	body := map[string]any{"contentType": "text", "content": text}
	var sent sentMessage
	var err error
	quote := ""
	if replyTo != nil {
		quote = quoteLine(*replyTo)
		err = t.g.do(ctx, http.MethodPost, chatPath(chat)+"/messages/replyWithQuote",
			map[string]any{"messageIds": []string{replyTo.ID}, "replyMessage": map[string]any{"body": body}}, &sent)
	} else {
		err = t.g.do(ctx, http.MethodPost, chatPath(chat)+"/messages", map[string]any{"body": body}, &sent)
	}
	if err != nil {
		t.s.Logger.Error("Teams: failed to send a message: " + err.Error())
		return err
	}
	if sent.ID == "" {
		return nil // sent; the next poll shows it
	}
	if sent.CreatedDateTime.IsZero() {
		sent.CreatedDateTime = time.Now()
	}
	key := t.key(chat)
	t.s.AddMessage(key, types.Message{ID: sent.ID, Sender: "You", SenderID: t.userID(), Content: text,
		Quote: quote, Timestamp: sent.CreatedDateTime, FromMe: true})
	t.mu.Lock()
	ref := t.chatStateLocked(chat).ref
	t.mu.Unlock()
	if ref.ID != "" {
		t.s.UpdateChat(state.ChatUpdate{Ref: ref, LastMsg: oneLine(text), LastTime: sent.CreatedDateTime})
	}
	t.s.Notify()
	return nil
}

// quoteLine is how a quoted message is shown above a reply: "Sender: text".
func quoteLine(m types.Message) string {
	name := m.Sender
	if m.FromMe {
		name = "You"
	}
	return name + ": " + m.Content
}

func (t *Teams) SendEdit(chat string, target types.Message, text string) error {
	switch {
	case !target.FromMe:
		return errors.New("you can only edit your own messages")
	case target.Deleted:
		return errors.New("deleted messages can't be edited")
	case target.ImagePath != "":
		return errors.New("only text messages can be edited")
	}
	err := t.g.do(context.Background(), http.MethodPatch, chatPath(chat)+"/messages/"+url.PathEscape(target.ID),
		map[string]any{"body": map[string]any{"contentType": "text", "content": text}}, nil)
	if err != nil {
		t.s.Logger.Error("Teams: failed to edit a message: " + err.Error())
		return err
	}
	t.s.EditMessage(t.key(chat), target.ID, text, time.Now())
	t.s.Notify()
	return nil
}

// SendReaction reacts to a message; an empty emoji removes the user's reaction.
func (t *Teams) SendReaction(chat string, target types.Message, emoji string) error {
	ctx := context.Background()
	path := chatPath(chat) + "/messages/" + url.PathEscape(target.ID)
	if emoji == "" {
		current := target.Reactions["me"]
		if current == "" {
			return errors.New("you have not reacted to this message")
		}
		if err := t.g.do(ctx, http.MethodPost, path+"/unsetReaction", map[string]string{"reactionType": current}, nil); err != nil {
			return err
		}
	} else if err := t.g.do(ctx, http.MethodPost, path+"/setReaction", map[string]string{"reactionType": emoji}, nil); err != nil {
		t.s.Logger.Error("Teams: failed to react: " + err.Error())
		return err
	}
	t.s.SetReaction(t.key(chat), target.ID, "me", emoji)
	t.s.Notify()
	return nil
}

func (t *Teams) SendFile(chat, path string) error {
	return errors.New("Teams does not support sending files yet")
}

// MarkRead tells Teams that the user read the chat, unless read receipts are
// turned off. It runs in the background.
func (t *Teams) MarkRead(chat string, n int) {
	if n <= 0 || !t.s.ReadReceipts() {
		return
	}
	t.meMu.RLock()
	user := map[string]string{"id": t.me.id, "tenantId": t.me.tenant}
	t.meMu.RUnlock()
	go func() {
		err := t.g.do(context.Background(), http.MethodPost, chatPath(chat)+"/markChatReadForUser", map[string]any{"user": user}, nil)
		if err != nil {
			t.s.Logger.Warning("Teams: failed to mark a chat as read: " + err.Error())
		}
	}()
}
