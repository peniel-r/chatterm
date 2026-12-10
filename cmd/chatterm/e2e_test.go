package main

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/peniel-r/chatterm/internal/ipc"
)

// probe is the terminal: it counts what the program writes and when.
type probe struct {
	bytes, writes atomic.Int64
	last          atomic.Int64 // unix nanos of the last write
	ch            chan struct{}
}

func (p *probe) Write(b []byte) (int, error) {
	p.bytes.Add(int64(len(b)))
	p.writes.Add(1)
	p.last.Store(time.Now().UnixNano())
	select {
	case p.ch <- struct{}{}:
	default:
	}
	return len(b), nil
}

// quiet waits until nothing was written for d.
func (p *probe) quiet(d time.Duration) {
	for time.Since(time.Unix(0, p.last.Load())) < d {
		time.Sleep(time.Millisecond)
	}
}

type e2eStats struct {
	name    string
	samples []time.Duration
	bytes   int64
	writes  int64
	silent  int // interactions that produced no output at all
}

func (s e2eStats) String() string {
	d := slices.Clone(s.samples)
	if len(d) == 0 {
		return fmt.Sprintf("%-28s no output (%d interactions)", s.name, s.silent)
	}
	slices.Sort(d)
	var sum time.Duration
	for _, x := range d {
		sum += x
	}
	at := func(q float64) time.Duration { return d[min(int(float64(len(d))*q), len(d)-1)] }
	ms := func(x time.Duration) string { return fmt.Sprintf("%.2fms", float64(x.Microseconds())/1000) }
	return fmt.Sprintf("%-28s %8s %8s %8s %8s %10d", s.name, ms(sum/time.Duration(len(d))), ms(at(.5)), ms(at(.95)), ms(d[len(d)-1]),
		s.bytes/int64(len(d)))
}

// TestE2ELatency measures, on the real program and its renderer, the time from
// an input or backend event until the last terminal byte of the frame it
// causes, on the same chat as the Rust frontend's bench_latency (2000
// messages, 120x40). Skipped unless WA_BENCH is set:
//
//	WA_BENCH=1 go test ./cmd/chatterm -run TestE2ELatency -v -count=1
func TestE2ELatency(t *testing.T) {
	if os.Getenv("WA_BENCH") == "" {
		t.Skip("benchmark: set WA_BENCH=1")
	}
	envInt := func(k string, d int) int {
		if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
			return v
		}
		return d
	}
	size := envInt("WA_MSGS", 2000) // messages in the chat
	n := envInt("WA_N", 300)        // measured interactions per row
	base := make([]ipc.Message, size)
	for i := range base {
		base[i] = ipc.Message{ID: fmt.Sprint(i), Sender: "Alice", FromMe: i%3 == 0,
			Content: strings.Repeat("some message text 日本語 ", 1+i%6), Time: "09:00", Date: "May 6, 2026"}
	}

	extra := make([]ipc.Message, n+25)
	for i := range extra {
		extra[i] = ipc.Message{ID: fmt.Sprintf("n%d", i), Sender: "Alice", FromMe: i%3 == 0,
			Content: strings.Repeat("some message text 日本語 ", 1+(size+i)%6), Time: "09:00", Date: "May 6, 2026"}
	}

	out := &probe{ch: make(chan struct{}, 1024)}
	m := newModel(&link{}, &sink{})
	m.focus = focusMessages
	p := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(out), tea.WithWindowSize(120, 40),
		tea.WithColorProfile(colorprofile.TrueColor), tea.WithImageProtocol(tea.ImageProtocolHalfBlocks), tea.WithoutSignals())
	done := make(chan struct{})
	go func() { p.Run(); close(done) }()
	defer func() { p.Send(tea.Quit()); <-done }()

	chat := func(jid, name string) ipc.Chat {
		return ipc.Chat{ID: jid, Name: name, Search: strings.ToLower(name), Time: "09:00"}
	}
	p.Send(backendMsg(ipc.Event{Type: "chats", Providers: online, Chats: []ipc.Chat{chat("1", "Alice"), chat("2", "Bob")}}))
	p.Send(backendMsg(ipc.Event{Type: "messages", Chat: "1", Messages: base}))
	time.Sleep(300 * time.Millisecond)
	out.quiet(50 * time.Millisecond)

	measure := func(name string, prep func(i int) tea.Msg) e2eStats {
		s := e2eStats{name: name}
		run := func(i int, record bool) {
			msg := prep(i)
			for len(out.ch) > 0 {
				<-out.ch
			}
			b0, w0 := out.bytes.Load(), out.writes.Load()
			start := time.Now()
			p.Send(msg)
			select {
			case <-out.ch:
				out.quiet(3 * time.Millisecond) // the frame may take several writes
				if record {
					s.samples = append(s.samples, time.Unix(0, out.last.Load()).Sub(start))
					s.bytes += out.bytes.Load() - b0
					s.writes += out.writes.Load() - w0
				}
			case <-time.After(300 * time.Millisecond):
				if record {
					s.silent++
				}
			}
			// Bubble Tea draws at once only if the last frame is over a frame period old (16.7ms at 60 fps).
			time.Sleep(40 * time.Millisecond)
		}
		for i := range 20 {
			run(i, false)
		}
		for i := range n {
			run(i, true)
		}
		return s
	}

	wheel := func(i int) tea.Msg {
		b := tea.MouseWheelDown
		if i%2 == 1 {
			b = tea.MouseWheelUp
		}
		return tea.MouseWheelMsg{X: 80, Y: 10, Button: b}
	}
	p.Send(wheel(1))
	time.Sleep(50 * time.Millisecond)

	rows := []e2eStats{
		measure("wheel scroll", wheel),
		measure("select next/previous (j/k)", func(i int) tea.Msg {
			c := 'k'
			if i%2 == 1 {
				c = 'j'
			}
			return tea.KeyPressMsg{Code: c, Text: string(c)}
		}),
		measure("new message arrives", func(i int) tea.Msg {
			// The chat grows by one message each time, with different text.
			msgs := append(base[:size:size], extra[:i+1]...)
			return backendMsg(ipc.Event{Type: "messages", Chat: "1", Messages: msgs})
		}),
		measure("resize (120 <-> 100 cols)", func(i int) tea.Msg {
			if i%2 == 0 {
				return tea.WindowSizeMsg{Width: 100, Height: 40}
			}
			return tea.WindowSizeMsg{Width: 120, Height: 40}
		}),
	}
	fmt.Printf("%-28s %8s %8s %8s %8s %10s\n", "go (bubble tea)", "mean", "p50", "p95", "max", "bytes/op")
	for _, r := range rows {
		fmt.Println(r)
		if r.silent > 0 {
			fmt.Printf("    (%d of %d interactions produced no output)\n", r.silent, n)
		}
		if len(r.samples) > 0 {
			fmt.Printf("    %.1f writes per frame\n", float64(r.writes)/float64(len(r.samples)))
		}
	}
}
