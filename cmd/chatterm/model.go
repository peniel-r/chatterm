package main

import (
	"encoding/json"
	"fmt"
	"image"
	"net"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	// Decoders for the formats the backend caches.
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/webp"

	"github.com/peniel-r/chatterm/internal/ipc"
	"github.com/peniel-r/chatterm/internal/provider"
)

type focus int

const (
	focusChats focus = iota
	focusSearch
	focusMessages
	focusInput
)

const (
	minWidth, minHeight = chatInner + 14, 10 // 14: panes' borders and a 10-column message pane
	chatInner           = 28
)

// link is shared between the program and its model copies: the model needs
// the program to start a reader after reconnecting.
type link struct {
	prog  *tea.Program
	debug bool
}

type tickMsg time.Time

// settledMsg ends the wait after a resize before images are placed again.
type settledMsg struct{}

type model struct {
	link *link
	conn net.Conn
	enc  *json.Encoder
	err  error // fatal: shown after the program exits

	w, h    int
	support tea.ImageSupportMsg

	focus      focus
	allChats   []ipc.Chat
	chats      []ipc.Chat
	chatScroll int
	selected   int
	search     string

	messages     []ipc.Message
	messagesChat string
	msgScroll    int // -1: stick to the bottom
	selID        string
	showEdits    bool

	target    *ipc.Message // replied/reacted/edited message
	reacting  bool
	editing   bool
	input     []rune
	cursor    int
	status    string
	statusAt  time.Time
	syncCount int
	lastHist  time.Time

	providers []ipc.ProviderInfo     // the chat services and their state, as last reported
	filter    string                 // ID of the only service whose chats are listed, "" for all
	pairIdx   int                    // which of the services waiting to be linked is shown
	images    map[string]image.Image // decoded by path; nil if unreadable

	// Rendered messages are cached: re-wrapping and styling a long chat on
	// every frame is what made redraws slow. See view.go.
	msgCache map[string]renderedMsg // by message ID
	tr       transcript             // all messages of the open chat
	version  int                    // changes whenever messages changes

	// direct draws images with plain Kitty placements instead of Bubble Tea:
	// nil unless the terminal needs it (kittylayer.go).
	direct       *kittyLayer
	cellW, cellH int // cell size in pixels when configured (images.go), else 0
	quitting     bool
}

func newModel(l *link, conn net.Conn) *model {
	m := &model{link: l, msgScroll: -1, images: map[string]image.Image{}, support: tea.ImageSupportMsg{CellWidth: 10, CellHeight: 20}}
	m.setConn(conn)
	return m
}

func (m *model) setConn(conn net.Conn) {
	m.conn = conn
	m.enc = json.NewEncoder(conn)
}

func (m *model) Init() tea.Cmd {
	m.request(ipc.Request{Cmd: "chats"})
	return tick()
}

func tick() tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// request writes one request line. A failed write means the backend is gone,
// which the reader reports.
func (m *model) request(r ipc.Request) {
	if m.enc != nil {
		_ = m.enc.Encode(r)
	}
}

func (m *model) flash(s string) {
	m.status, m.statusAt = s, time.Now()
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, cmd := m.update(msg)
	if _, resized := msg.(tea.WindowSizeMsg); resized && m.direct != nil {
		if wait := m.direct.resized(); wait > 0 {
			cmd = tea.Batch(cmd, tea.Tick(wait+10*time.Millisecond, func(time.Time) tea.Msg { return settledMsg{} }))
		}
	}
	if m.direct != nil && !m.quitting {
		if seq := m.direct.sync(m.screenImages()); seq != "" {
			cmd = tea.Batch(cmd, tea.Raw(seq))
		}
	}
	return m, cmd
}

// quit ends the program, taking the images off the screen first when the
// layer drew them.
func (m *model) quit() tea.Cmd {
	if m.direct == nil {
		return tea.Quit
	}
	m.quitting = true
	return tea.Sequence(tea.Raw(m.direct.clear()), tea.Quit)
}

func (m *model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tickMsg:
		return m, tick() // redraws the status flash and sync indicator
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.ensureChatVisible()
	case tea.ImageSupportMsg:
		if m.cellW > 0 { // configured: the terminal's answer is a default it could not improve
			msg.CellWidth, msg.CellHeight = m.cellW, m.cellH
		}
		m.support = msg
	case backendMsg:
		m.backendEvent(ipc.Event(msg))
	case backendGoneMsg:
		m.flash("Backend stopped, reconnecting…")
		m.conn.Close()
		return m, reconnect(m.link.debug)
	case reconnectedMsg:
		if msg.err != nil {
			m.err = msg.err
			return m, m.quit()
		}
		m.setConn(msg.conn)
		go pump(m.link.prog, msg.conn)
		m.providers = nil
		m.request(ipc.Request{Cmd: "chats"})
		m.loadMessages()
	case tea.KeyPressMsg:
		return m, m.key(msg)
	case tea.PasteMsg:
		m.paste(msg.Content)
	case tea.MouseWheelMsg:
		mo := msg.Mouse()
		delta := 3
		if mo.Button == tea.MouseWheelUp {
			delta = -3
		}
		if mo.X < chatInner+2 {
			m.selectChat(m.selected + delta/3)
		} else {
			m.scrollMessages(delta)
		}
	}
	return m, nil
}

func (m *model) backendEvent(e ipc.Event) {
	switch e.Type {
	case "update":
		m.request(ipc.Request{Cmd: "chats"})
		m.loadMessages()
	case "history":
		m.syncCount++
		m.lastHist = time.Now()
	case "chats":
		m.providers = e.Providers
		if _, ok := m.service(m.filter); m.filter != "" && !ok {
			m.filter = "" // the filtered service is gone
		}
		m.allChats = e.Chats
		m.refreshChats()
	case "messages":
		if e.Chat == m.messagesChat {
			m.setMessages(e.Messages)
		}
	case "status", "error":
		m.flash(e.Text)
	}
}

// syncDone: history arrives in batches, the sync counts as done once no new
// batch arrived for a while.
func (m *model) syncDone() bool {
	return !m.lastHist.IsZero() && time.Since(m.lastHist) >= 8*time.Second
}

// ── Chats ─────────────────────────────────────────────────────────────────

type dims struct{ msgInner, rows int } // inner message width, rows of both panes below their title

func (m *model) dims() dims {
	inner := max(m.h-7, 3)
	return dims{msgInner: max(m.w-chatInner-4, 10), rows: max(inner-2, 1)}
}

func (m *model) selectedChat() (ipc.Chat, bool) {
	if m.selected < 0 || m.selected >= len(m.chats) {
		return ipc.Chat{}, false
	}
	return m.chats[m.selected], true
}

// serviceOf returns what the backend reported about the chat service that
// owns chat key. A service it did not report is assumed to do everything: the
// backend refuses what it can not.
func (m *model) serviceOf(key string) ipc.ProviderInfo {
	id, _, _ := provider.Split(key)
	for _, p := range m.providers {
		if p.ID == id {
			return p
		}
	}
	return ipc.ProviderInfo{Name: "This service", Capabilities: provider.Capabilities{
		Reply: true, React: true, Edit: true, Files: true, ReadReceipts: true, Pin: true}}
}

// unsupported tells the user that the open chat's service lacks a feature,
// unless ok. It reports ok.
func (m *model) unsupported(ok bool, what string) bool {
	if !ok {
		m.flash(m.serviceOf(m.selectedKey()).Name + " does not support " + what)
	}
	return ok
}

// pending are the providers waiting to be linked: each shows a QR code or a
// sign-in code.
func (m *model) pending() []ipc.ProviderInfo {
	var out []ipc.ProviderInfo
	for _, p := range m.providers {
		if p.QR != "" {
			out = append(out, p)
		}
	}
	return out
}

// pairing is the provider whose link screen is shown (Tab switches between
// several), if any.
func (m *model) pairing() (p ipc.ProviderInfo, ok bool) {
	pending := m.pending()
	if len(pending) == 0 {
		return p, false
	}
	return pending[m.pairIdx%len(pending)], true
}

func (m *model) selectedKey() string {
	c, _ := m.selectedChat()
	return c.ID
}

// filterChats keeps the chats whose search text contains every word of query.
func filterChats(chats []ipc.Chat, query string) []ipc.Chat {
	terms := strings.Fields(strings.ToLower(query))
	out := make([]ipc.Chat, 0, len(chats))
next:
	for _, c := range chats {
		for _, t := range terms {
			if !strings.Contains(c.Search, t) {
				continue next
			}
		}
		out = append(out, c)
	}
	return out
}

// byService keeps the chats of the service chosen with f, all if none is.
func (m *model) byService(chats []ipc.Chat) []ipc.Chat {
	if m.filter == "" {
		return chats
	}
	out := make([]ipc.Chat, 0, len(chats))
	for _, c := range chats {
		if c.Provider == m.filter {
			out = append(out, c)
		}
	}
	return out
}

// service returns what the backend reported about a service, by ID.
func (m *model) service(id string) (ipc.ProviderInfo, bool) {
	for _, p := range m.providers {
		if p.ID == id {
			return p, true
		}
	}
	return ipc.ProviderInfo{}, false
}

// tagOf is the mark in front of a chat in the list: "[T] ". There is none
// while only one service is connected, as nothing needs telling apart.
func (m *model) tagOf(c ipc.Chat) string {
	if len(m.providers) < 2 {
		return ""
	}
	p, ok := m.service(c.Provider)
	if !ok {
		return ""
	}
	tag := p.Tag
	if tag == "" && p.Name != "" {
		tag = strings.ToUpper(p.Name[:1])
	}
	if tag == "" {
		return ""
	}
	return "[" + tag + "] "
}

// nextFilter cycles the service filter: all chats, then each service in turn.
func (m *model) nextFilter() {
	if len(m.providers) < 2 {
		only := "No service"
		if len(m.providers) == 1 {
			only = "Only " + m.providers[0].Name
		}
		m.flash(only + " is connected, so there is nothing to filter. To add Teams, set CHATTERM_TEAMS_CLIENT_ID and restart the backend.")
		return
	}
	next := m.providers[0].ID // from "all" (or a service that is gone) to the first
	for i, p := range m.providers {
		if p.ID != m.filter {
			continue
		}
		if i+1 < len(m.providers) {
			next = m.providers[i+1].ID
		} else {
			next = "" // after the last: all again
		}
	}
	m.filter = next
	if p, ok := m.service(next); ok {
		m.flash("Showing only " + p.Name + " chats")
	} else {
		m.flash("Showing the chats of all services")
	}
	m.refreshChats()
}

// refreshChats re-applies the service filter and the search to the backend's list, keeping
// the selection on the same chat even if the order changed.
func (m *model) refreshChats() {
	key := m.selectedKey()
	m.chats = filterChats(m.byService(m.allChats), m.search)
	m.selected = max(min(m.selected, len(m.chats)-1), 0)
	for i, c := range m.chats {
		if c.ID == key {
			m.selected = i
		}
	}
	m.ensureChatVisible()
	if m.focus == focusMessages || m.focus == focusInput {
		m.markSelectedRead()
	}
	m.loadMessages()
}

func (m *model) loadMessages() {
	key := m.selectedKey()
	if key != m.messagesChat {
		m.resetMessages()
		m.messagesChat = key
	}
	if key != "" {
		m.request(ipc.Request{Cmd: "messages", Chat: key})
	}
}

func (m *model) setSearch(q string) {
	m.search = q
	m.selected, m.chatScroll, m.msgScroll = 0, 0, -1
	m.clearTarget()
	m.chats = filterChats(m.allChats, q)
	m.loadMessages()
}

func (m *model) clearTarget() {
	m.selID, m.target, m.reacting, m.editing = "", nil, false, false
}

// markSelectedRead clears the open chat's unread counter; the backend sends
// read receipts if turned on.
func (m *model) markSelectedRead() {
	if m.selected >= len(m.chats) || m.chats[m.selected].Unread == 0 {
		return
	}
	key := m.chats[m.selected].ID
	m.chats[m.selected].Unread = 0
	for i := range m.allChats {
		if m.allChats[i].ID == key {
			m.allChats[i].Unread = 0
		}
	}
	m.request(ipc.Request{Cmd: "mark_read", Chat: key})
}

func (m *model) ensureChatVisible() {
	vis := m.dims().rows
	if m.selected < m.chatScroll {
		m.chatScroll = m.selected
	} else if m.selected >= m.chatScroll+vis {
		m.chatScroll = m.selected + 1 - vis
	}
	m.chatScroll = max(min(m.chatScroll, len(m.chats)-vis), 0)
}

func (m *model) selectChat(i int) {
	if i < 0 || i >= len(m.chats) || i == m.selected {
		return
	}
	m.selected, m.msgScroll = i, -1
	m.clearTarget()
	m.ensureChatVisible()
	m.loadMessages()
}

// ── Messages ──────────────────────────────────────────────────────────────

func (m *model) selectedMessage() *ipc.Message {
	if m.selID == "" {
		return nil
	}
	for i := range m.messages {
		if m.messages[i].ID == m.selID {
			return &m.messages[i]
		}
	}
	return nil
}

// moveSelection selects the next (delta > 0) or previous message and scrolls
// it into view. Moving down past the last message clears the selection and
// follows new messages again; the first move up selects the last message.
func (m *model) moveSelection(delta int) {
	n := len(m.messages)
	cur := n
	for i := range m.messages {
		if m.messages[i].ID == m.selID {
			cur = i
		}
	}
	i := max(cur+delta, 0)
	if i >= n {
		m.selID, m.msgScroll = "", -1
		return
	}
	m.selID = m.messages[i].ID

	d := m.dims()
	lines, starts, _ := m.messageLines(d.msgInner)
	start, end := starts[i], len(lines)
	if i+1 < n {
		end = starts[i+1]
	}
	maxOff := max(len(lines)-d.rows, 0)
	off := maxOff
	if m.msgScroll >= 0 {
		off = min(m.msgScroll, maxOff)
	}
	rows := max(d.rows-1, 0) // the last row may show "↓ more lines"
	if start < off {
		off = start
	} else if end > off+rows {
		off = min(start, end-rows)
	}
	m.msgScroll = -1
	if off < maxOff {
		m.msgScroll = off
	}
}

func (m *model) maxMsgScroll() int {
	if _, ok := m.selectedChat(); !ok {
		return 0
	}
	d := m.dims()
	lines, _, _ := m.messageLines(d.msgInner)
	return max(len(lines)-d.rows, 0)
}

// scrollMessages moves the message view by delta lines (negative = up).
func (m *model) scrollMessages(delta int) {
	mx := m.maxMsgScroll()
	pos := mx
	if m.msgScroll >= 0 && m.msgScroll <= mx {
		pos = m.msgScroll
	}
	pos += delta
	m.msgScroll = -1 // back at the bottom: follow new messages again
	if pos < mx {
		m.msgScroll = max(pos, 0)
	}
}

// image returns the decoded picture at path, nil if it can't be read.
func (m *model) image(path string) image.Image {
	if img, ok := m.images[path]; ok {
		return img
	}
	var img image.Image
	if f, err := os.Open(path); err == nil {
		img, _, _ = image.Decode(f)
		f.Close()
	}
	m.images[path] = img
	return img
}

// ── Keys ──────────────────────────────────────────────────────────────────

func (m *model) key(k tea.KeyPressMsg) tea.Cmd {
	name := k.String()
	switch name {
	case "ctrl+c":
		return m.quit()
	case "ctrl+f":
		m.focus = focusSearch
		return nil
	case "tab":
		if len(m.pending()) > 1 { // the link screen: next service
			m.pairIdx++
			return nil
		}
	}
	switch m.focus {
	case focusSearch:
		m.keySearch(name, k)
	case focusChats:
		return m.keyChats(name)
	case focusMessages:
		m.keyMessages(name)
	case focusInput:
		m.keyInput(name, k)
	}
	return nil
}

func (m *model) keyChats(k string) tea.Cmd {
	page := m.dims().rows
	switch k {
	case "q":
		return m.quit()
	case "/":
		m.focus = focusSearch
	case "f":
		m.nextFilter()
	case "esc":
		if m.search != "" {
			m.setSearch("")
		}
	case "j", "down":
		m.selectChat(m.selected + 1)
	case "k", "up":
		m.selectChat(m.selected - 1)
	case "pgdown":
		m.selectChat(min(m.selected+page, len(m.chats)-1))
	case "pgup":
		m.selectChat(max(m.selected-page, 0))
	case "home", "g":
		m.selectChat(0)
	case "end", "G":
		m.selectChat(len(m.chats) - 1)
	case "enter":
		if len(m.chats) > 0 {
			m.focus, m.msgScroll = focusInput, -1
			m.markSelectedRead()
		}
	case "tab":
		if len(m.chats) > 0 {
			m.focus = focusMessages
			m.markSelectedRead()
		}
	}
	return nil
}

// keySearch: typing filters the list; Enter opens the selected match.
func (m *model) keySearch(name string, k tea.KeyPressMsg) {
	switch name {
	case "esc":
		m.focus = focusChats
		m.setSearch("")
	case "tab":
		m.focus = focusChats // keep the filter
	case "enter":
		if len(m.chats) > 0 {
			m.focus = focusInput
			m.markSelectedRead()
		}
	case "down", "ctrl+n", "ctrl+j":
		m.selectChat(m.selected + 1)
	case "up", "ctrl+p", "ctrl+k":
		m.selectChat(m.selected - 1)
	case "backspace", "ctrl+h":
		if r := []rune(m.search); len(r) > 0 {
			m.setSearch(string(r[:len(r)-1]))
		}
	case "ctrl+w", "ctrl+u":
		m.setSearch("")
	default:
		if t := typed(k); t != "" {
			m.setSearch(m.search + t)
		}
	}
}

func (m *model) keyMessages(k string) {
	page := m.dims().rows
	switch k {
	case "esc":
		if m.selID != "" {
			m.selID = ""
		} else {
			m.focus = focusChats
		}
	case "q":
		m.focus = focusChats
	case "tab", "i":
		m.focus = focusInput
	case "j", "down":
		m.moveSelection(1)
	case "k", "up":
		m.moveSelection(-1)
	case "r", "+":
		caps := m.serviceOf(m.selectedKey()).Capabilities
		if k == "r" && !m.unsupported(caps.Reply, "replies") || k == "+" && !m.unsupported(caps.React, "reactions") {
			return
		}
		sel := m.selectedMessage()
		if sel == nil {
			m.flash("Select a message with k/↑ first")
			return
		}
		t := *sel
		m.target, m.reacting, m.focus = &t, k == "+", focusInput
	case "pgdown", "ctrl+d", "space":
		m.scrollMessages(page)
	case "pgup", "ctrl+u":
		m.scrollMessages(-page)
	case "g", "home":
		m.msgScroll = 0
	case "G", "end":
		m.msgScroll, m.selID = -1, ""
	case "e":
		if !m.unsupported(m.serviceOf(m.selectedKey()).Capabilities.Edit, "editing messages") {
			return
		}
		sel := m.selectedMessage()
		switch {
		case sel == nil:
			m.flash("Select one of your messages with k/↑ first")
		case !sel.FromMe:
			m.flash("You can only edit your own messages")
		case sel.Deleted || sel.ImagePath != "":
			m.flash("Only text messages can be edited")
		default:
			t := *sel
			m.input = []rune(t.Content)
			m.cursor = len(m.input)
			m.target, m.editing, m.focus = &t, true, focusInput
		}
	case "h":
		m.showEdits = !m.showEdits
		if m.showEdits {
			m.flash("Showing edit history")
		} else {
			m.flash("Edit history hidden")
		}
	}
}

func (m *model) keyInput(name string, k tea.KeyPressMsg) {
	page := m.dims().rows
	cur := m.cursor
	switch name {
	case "esc":
		if m.target != nil {
			if m.editing {
				m.input, m.cursor = nil, 0
			}
			m.target, m.reacting, m.editing = nil, false, false
		} else {
			m.focus = focusMessages
		}
	case "tab":
		m.focus = focusChats
	case "enter":
		m.submit()
	case "pgup":
		m.scrollMessages(-page)
	case "pgdown":
		m.scrollMessages(page)
	case "backspace", "ctrl+h":
		if cur > 0 {
			m.input = append(m.input[:cur-1], m.input[cur:]...)
			m.cursor--
		}
	case "delete":
		if cur < len(m.input) {
			m.input = append(m.input[:cur], m.input[cur+1:]...)
		}
	case "ctrl+w": // delete the word before the cursor
		end := cur
		for end > 0 && m.input[end-1] == ' ' {
			end--
		}
		for end > 0 && m.input[end-1] != ' ' {
			end--
		}
		m.input = append(m.input[:end], m.input[cur:]...)
		m.cursor = end
	case "left":
		m.cursor = max(cur-1, 0)
	case "right":
		m.cursor = min(cur+1, len(m.input))
	case "ctrl+a", "home":
		m.cursor = 0
	case "ctrl+e", "end":
		m.cursor = len(m.input)
	case "ctrl+k":
		m.input = m.input[:cur]
	case "ctrl+u":
		m.input = append([]rune(nil), m.input[cur:]...)
		m.cursor = 0
	default:
		if t := typed(k); t != "" {
			m.insert(t)
		}
	}
}

// typed is the text a key press types, "" for control keys.
func typed(k tea.KeyPressMsg) string {
	if k.Mod&(tea.ModCtrl|tea.ModAlt) != 0 {
		return ""
	}
	return k.Text
}

func (m *model) paste(s string) {
	switch m.focus {
	case focusInput:
		m.insert(s)
	case focusSearch:
		s = strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\n", " ")
		m.setSearch(m.search + s)
	}
}

// insert adds text at the cursor. Newlines become spaces: the input is one line.
func (m *model) insert(s string) {
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.NewReplacer("\n", " ", "\t", " ").Replace(s)
	r := []rune(s)
	m.input = append(m.input[:m.cursor], append(r, m.input[m.cursor:]...)...)
	m.cursor += len(r)
}

// submit sends what is in the input: a reaction, an edit, a file (/file
// <path>), or a text message, replying to the target if one is set.
func (m *model) submit() {
	text := string(m.input)
	trimmed := strings.TrimSpace(text)
	key := m.selectedKey()
	if trimmed == "" && !m.reacting || key == "" {
		return
	}
	target, reacting, editing := m.target, m.reacting, m.editing
	m.input, m.cursor = nil, 0
	m.target, m.reacting, m.editing = nil, false, false
	switch {
	case editing && target != nil:
		if text != target.Content {
			m.request(ipc.Request{Cmd: "edit", Chat: key, Msg: target.ID, Text: text})
		}
	case reacting && target != nil:
		m.request(ipc.Request{Cmd: "react", Chat: key, Msg: target.ID, Emoji: trimmed})
	default:
		m.msgScroll = -1
		if path, ok := strings.CutPrefix(trimmed, "/file "); ok {
			if !m.unsupported(m.serviceOf(key).Capabilities.Files, "sending files") {
				return
			}
			m.flash("Uploading…")
			m.request(ipc.Request{Cmd: "send_file", Chat: key, Path: path})
			return
		}
		r := ipc.Request{Cmd: "send", Chat: key, Text: text}
		if target != nil {
			r.ReplyTo = target.ID
		}
		m.request(r)
	}
}

func quoteLine(msg ipc.Message) string {
	name := msg.Sender
	if msg.FromMe {
		name = "You"
	}
	return fmt.Sprintf("%s: %s", name, msg.Content)
}

func trunc(s string, w int) string { return ansi.Truncate(s, w, "…") }

func (m *model) hasQR() bool {
	_, ok := m.pairing()
	return ok
}
