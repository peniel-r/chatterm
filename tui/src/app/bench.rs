//! Latency of the frontend on a long chat, to compare with the Bubble Tea
//! frontend (cmd/whatsapp-tui-bt, TestE2ELatency): from an input or backend
//! event until the terminal bytes are produced. Ignored by default:
//!
//!   NO_COLOR= cargo test --release --manifest-path tui/Cargo.toml bench -- --ignored --nocapture
//!
//! The chat is 2000 messages in a 120x40 terminal, the same as the Go side.

use std::io;
use std::sync::Arc;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::time::{Duration, Instant};

use ratatui::Terminal;
use ratatui::TerminalOptions;
use ratatui::Viewport;
use ratatui::backend::CrosstermBackend;
use ratatui::crossterm::event::{KeyEvent, MouseEvent, MouseEventKind};
use ratatui::layout::Rect;

use super::*;

/// Counts what ratatui writes to the terminal.
#[derive(Clone, Default)]
struct Counter {
    bytes: Arc<AtomicUsize>,
    writes: Arc<AtomicUsize>,
}

impl Write for Counter {
    fn write(&mut self, buf: &[u8]) -> io::Result<usize> {
        self.bytes.fetch_add(buf.len(), Ordering::Relaxed);
        self.writes.fetch_add(1, Ordering::Relaxed);
        Ok(buf.len())
    }
    fn flush(&mut self) -> io::Result<()> {
        Ok(())
    }
}

const W: u16 = 120;
const H: u16 = 40;

fn message(i: usize) -> Message {
    Message {
        id: i.to_string(),
        sender: "Alice".into(),
        from_me: i % 3 == 0,
        content: "some message text 日本語 ".repeat(1 + i % 6),
        time: "09:00".into(),
        date: "May 6, 2026".into(),
        ..Default::default()
    }
}

fn messages_event(n: usize) -> AppEvent {
    AppEvent::Backend(Event {
        r#type: "messages".into(),
        chat: "1".into(),
        messages: (0..n).map(message).collect(),
        ..Default::default()
    })
}

struct Rig {
    app: App,
    term: Terminal<CrosstermBackend<Counter>>,
    out: Counter,
}

impl Rig {
    /// An app with the chat open, drawn once.
    fn new(n: usize) -> Rig {
        let out = Counter::default();
        let term = Terminal::with_options(
            CrosstermBackend::new(out.clone()),
            TerminalOptions {
                viewport: Viewport::Fixed(Rect::new(0, 0, W, H)),
            },
        )
        .unwrap();
        let mut app = App::new(Box::new(io::sink()), Picker::halfblocks());
        (app.width, app.height) = (W as usize, H as usize);
        let chat = |jid: &str, name: &str| Chat {
            jid: jid.into(),
            name: name.into(),
            search: name.to_lowercase(),
            time: "09:00".into(),
            ..Default::default()
        };
        app.handle(AppEvent::Backend(Event {
            r#type: "chats".into(),
            connected: true,
            chats: vec![chat("1", "Alice"), chat("2", "Bob")],
            ..Default::default()
        }));
        app.handle(messages_event(n));
        app.focus = Focus::Messages;
        let mut rig = Rig { app, term, out };
        rig.draw();
        rig
    }

    fn draw(&mut self) {
        self.app.wanted.borrow_mut().clear();
        let app = &self.app;
        self.term.draw(|f| crate::ui::draw(f, app)).unwrap();
    }
}

struct Stats {
    name: &'static str,
    samples: Vec<Duration>,
    bytes: usize,
    writes: usize,
}

fn report(rows: &[Stats]) {
    println!(
        "{:<28} {:>8} {:>8} {:>8} {:>8} {:>10}",
        "rust (ratatui)", "mean", "p50", "p95", "max", "bytes/op"
    );
    for r in rows {
        let mut s = r.samples.clone();
        s.sort();
        let at = |q: f64| s[((s.len() as f64 * q) as usize).min(s.len() - 1)];
        let mean = s.iter().sum::<Duration>() / s.len() as u32;
        let us = |d: Duration| format!("{:.2}ms", d.as_secs_f64() * 1e3);
        println!(
            "{:<28} {:>8} {:>8} {:>8} {:>8} {:>10}",
            r.name,
            us(mean),
            us(at(0.5)),
            us(at(0.95)),
            us(*s.last().unwrap()),
            r.bytes / s.len()
        );
        let _ = r.writes;
    }
}

/// Times `op` (the interaction plus the draw it causes) `n` times after a
/// warm-up. `prep` runs outside the timer.
fn measure<P, T>(
    name: &'static str,
    rig: &mut Rig,
    n: usize,
    mut prep: P,
    mut op: impl FnMut(&mut Rig, T),
) -> Stats
where
    P: FnMut(usize) -> T,
{
    for i in 0..20 {
        let t = prep(i);
        op(rig, t);
    }
    let (b0, w0) = (
        rig.out.bytes.load(Ordering::Relaxed),
        rig.out.writes.load(Ordering::Relaxed),
    );
    let mut samples = Vec::with_capacity(n);
    for i in 0..n {
        let t = prep(i);
        let start = Instant::now();
        op(rig, t);
        samples.push(start.elapsed());
    }
    Stats {
        name,
        samples,
        bytes: rig.out.bytes.load(Ordering::Relaxed) - b0,
        writes: rig.out.writes.load(Ordering::Relaxed) - w0,
    }
}

fn wheel(down: bool) -> AppEvent {
    AppEvent::Term(TermEvent::Mouse(MouseEvent {
        kind: if down {
            MouseEventKind::ScrollDown
        } else {
            MouseEventKind::ScrollUp
        },
        column: 80,
        row: 10,
        modifiers: KeyModifiers::NONE,
    }))
}

#[test]
#[ignore = "benchmark: run with --release --ignored --nocapture"]
fn bench_latency() {
    let env = |k: &str, d: usize| std::env::var(k).ok().and_then(|v| v.parse().ok()).unwrap_or(d);
    let size = env("WA_MSGS", 2000); // messages in the chat
    let n_ops = env("WA_N", 400); // measured interactions per row
    let mut rows = vec![];

    // Nothing changed: the timer's redraw.
    let mut rig = Rig::new(size);
    rows.push(measure("redraw, nothing changed", &mut rig, n_ops, |_| (), |r, ()| r.draw()));

    // The wheel scrolls three lines (up and down alternately).
    let mut rig = Rig::new(size);
    rig.app.handle(wheel(false));
    rows.push(measure(
        "wheel scroll",
        &mut rig,
        n_ops,
        |i| wheel(i % 2 == 0),
        |r, e| {
            r.app.handle(e);
            r.draw();
        },
    ));

    // j/k moves the selection by one message.
    let mut rig = Rig::new(size);
    rows.push(measure(
        "select next/previous (j/k)",
        &mut rig,
        n_ops,
        |i| KeyCode::Char(if i % 2 == 0 { 'k' } else { 'j' }),
        |r, k| {
            r.app.key(KeyEvent::new(k, KeyModifiers::NONE));
            r.draw();
        },
    ));

    // A new message arrives in the open chat (the event is built outside the timer).
    let mut rig = Rig::new(size);
    rows.push(measure(
        "new message arrives",
        &mut rig,
        n_ops,
        |i| messages_event(size + 1 + i),
        |r, e| {
            r.app.handle(e);
            r.draw();
        },
    ));

    // The window changes size: every message is wrapped again, and the whole
    // screen is repainted.
    let mut rig = Rig::new(size);
    rows.push(measure(
        "resize (120 <-> 100 cols)",
        &mut rig,
        n_ops,
        |i| if i % 2 == 0 { 100u16 } else { W },
        |r, w| {
            r.app.width = w as usize;
            r.term.resize(Rect::new(0, 0, w, H)).unwrap();
            r.draw();
        },
    ));

    report(&rows);
}
