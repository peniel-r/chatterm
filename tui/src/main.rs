//! WhatsApp in your terminal: the ratatui frontend. The WhatsApp connection
//! lives in whatsapp-backend (Go, whatsmeow), a service that keeps running
//! without the TUI. This connects to its socket, ./backend.sock, starting it
//! first if needed, and talks JSON lines with it (see internal/ipc in the Go code).

mod app;
mod kitty;
mod ui;

use std::env;
use std::io::{self, BufRead, BufReader, Write};
use std::path::PathBuf;
use std::process::{Command, ExitCode, Stdio};
use std::sync::mpsc::{self, Sender};
use std::thread;
use std::time::Duration;

use ratatui::crossterm::event::{
    self, DisableBracketedPaste, DisableMouseCapture, EnableBracketedPaste, EnableMouseCapture,
};
use ratatui::crossterm::execute;
use ratatui_image::picker::{Picker, ProtocolType};

use app::{App, AppEvent};

const VERSION: &str = match option_env!("WHATSAPP_TUI_VERSION") {
    Some(v) => v,
    None => "dev",
};

#[cfg(unix)]
type IpcStream = std::os::unix::net::UnixStream;
#[cfg(windows)]
type IpcStream = std::net::TcpStream;

#[cfg(unix)]
fn connect_ipc() -> io::Result<IpcStream> {
    std::os::unix::net::UnixStream::connect("backend.sock")
}

#[cfg(windows)]
fn connect_ipc() -> io::Result<IpcStream> {
    let addr = std::fs::read_to_string("backend.addr")?;
    let addr = addr.trim();
    if addr.is_empty() {
        return Err(io::Error::new(io::ErrorKind::NotFound, "empty backend.addr"));
    }
    std::net::TcpStream::connect(addr)
}

#[cfg(unix)]
fn detach_process(cmd: &mut Command) {
    use std::os::unix::process::CommandExt;
    // Its own process group: Ctrl+C in this terminal must not stop it.
    cmd.process_group(0);
}

#[cfg(windows)]
fn detach_process(cmd: &mut Command) {
    use std::os::windows::process::CommandExt;
    const CREATE_NEW_PROCESS_GROUP: u32 = 0x0000_0200;
    const CREATE_NO_WINDOW: u32 = 0x0800_0000;
    // Its own process group without a console window: Ctrl+C in this terminal must not stop it.
    cmd.creation_flags(CREATE_NEW_PROCESS_GROUP | CREATE_NO_WINDOW);
}

const HELP: &str = "WhatsApp in your terminal.

Usage: whatsapp-tui [--debug] [--stop] [--version] [--help]

On first start a QR code is shown: scan it in WhatsApp under Linked Devices.
Session, chat history, media and the log (.log) are kept in the current folder.

The WhatsApp connection runs in whatsapp-backend, which keeps running after
you quit, so messages keep arriving (with desktop notifications). It is
started if it is not running: found next to this program, on PATH, or at
$WHATSAPP_BACKEND.

Images: the terminal is asked which graphics protocol it supports. In termica
that answer is wrong (it reports Sixel, which it cannot draw) and it does not
draw the Unicode placeholders of the Kitty mode, so there images are placed
directly with Kitty graphics. Set $WHATSAPP_TUI_IMAGES to kitty, direct, sixel,
iterm2 or halfblocks to choose one, or to auto to trust the terminal's answer.
$WHATSAPP_TUI_CELL (for example 10x24) sets the size of a cell in pixels, which
gives pictures their shape; termica cannot report it, so 10x24 is assumed there.

Options:
  --debug    start the backend with debug details, including message text, in the log
  --stop     stop the backend and exit
  --version  print the version and exit
  --help     show this help
";

fn main() -> ExitCode {
    let mut debug = false;
    for arg in env::args().skip(1) {
        match arg.trim_start_matches('-') {
            "version" => {
                println!("whatsapp-tui {VERSION}");
                return ExitCode::SUCCESS;
            }
            "help" | "h" => {
                print!("{HELP}");
                return ExitCode::SUCCESS;
            }
            "debug" => debug = true,
            "stop" => return stop(),
            _ => {
                eprint!("Unknown option {arg}\n\n{HELP}");
                return ExitCode::from(2);
            }
        }
    }

    let stream = match connect(debug) {
        Ok(s) => s,
        Err(e) => {
            eprintln!("Error: {e}");
            return ExitCode::FAILURE;
        }
    };
    let (tx, rx) = mpsc::channel();
    let writer = match start_reader(&stream, &tx) {
        Ok(w) => w,
        Err(e) => {
            eprintln!("Error: {e}");
            return ExitCode::FAILURE;
        }
    };

    let mut terminal = ratatui::init();
    let _ = execute!(io::stdout(), EnableMouseCapture, EnableBracketedPaste);
    // Asks the terminal for its graphics protocol and font size: after raw
    // mode is on and before anything else reads terminal input.
    let mut picker = Picker::from_query_stdio().unwrap_or_else(|_| Picker::halfblocks());
    let in_termica = env::var_os("TERMICA").is_some();
    let mode = image_mode(env::var("WHATSAPP_TUI_IMAGES").ok().as_deref(), in_termica);
    if let Images::Library(p) = mode {
        picker.set_protocol_type(p);
    }
    let term_tx = tx.clone();
    thread::spawn(move || {
        while let Ok(e) = event::read() {
            if term_tx.send(AppEvent::Term(e)).is_err() {
                return;
            }
        }
    });

    let mut app = App::new(writer, picker);
    app.direct = mode == Images::Direct;
    app.cell = cell_size(env::var("WHATSAPP_TUI_CELL").ok().as_deref(), in_termica);
    let result = loop {
        let r = app.run(&mut terminal, &rx);
        if r.is_err() || !app.backend_gone {
            break r;
        }
        // The backend stopped (logged out or restarted): connect again,
        // starting it if needed.
        app.flash("Backend stopped, reconnecting…");
        let _ = terminal.draw(|f| ui::draw(f, &app));
        match connect(debug).and_then(|s| start_reader(&s, &tx)) {
            Ok(w) => app.reconnected(w),
            Err(e) => break Err(e),
        }
    };

    if app.direct {
        let mut out = io::stdout().lock();
        let _ = out.write_all(app.clear_images().as_bytes());
        let _ = out.flush();
    }
    let _ = execute!(io::stdout(), DisableMouseCapture, DisableBracketedPaste);
    ratatui::restore();
    if let Err(e) = result {
        eprintln!("Error: {e}");
        return ExitCode::FAILURE;
    }
    ExitCode::SUCCESS
}

/// How images are drawn.
#[derive(Debug, PartialEq, Eq, Clone, Copy)]
enum Images {
    /// ratatui-image's, with the protocol the terminal reported.
    Auto,
    /// ratatui-image's, with this protocol.
    Library(ProtocolType),
    /// Plain Kitty placements written by kitty.rs.
    Direct,
}

/// How to draw images. `choice` is $WHATSAPP_TUI_IMAGES. Without one, termica
/// (it sets TERMICA=1) gets direct placements: its ConPTY hides the Kitty
/// answer and reports Sixel instead, which it cannot draw, and it draws Kitty
/// graphics but not the Unicode placeholders of ratatui-image's Kitty mode.
fn image_mode(choice: Option<&str>, in_termica: bool) -> Images {
    match choice.map(|c| c.trim().to_ascii_lowercase()).as_deref() {
        Some("kitty") => Images::Library(ProtocolType::Kitty),
        Some("direct") => Images::Direct,
        Some("sixel") => Images::Library(ProtocolType::Sixel),
        Some("iterm2") => Images::Library(ProtocolType::Iterm2),
        Some("halfblocks") => Images::Library(ProtocolType::Halfblocks),
        Some("") | None if in_termica => Images::Direct,
        _ => Images::Auto,
    }
}

/// The size of a cell in pixels, if it has to be set: `choice` is
/// $WHATSAPP_TUI_CELL ("10x24"), else termica's, which cannot report it (ConPTY
/// swallows the reply to the size query). A value that doesn't parse is not
/// replaced by a guess.
fn cell_size(choice: Option<&str>, in_termica: bool) -> Option<(u16, u16)> {
    match choice.map(str::trim) {
        Some(c) if !c.is_empty() => {
            let c = c.to_ascii_lowercase();
            let (w, h) = c.split_once('x')?;
            match (w.trim().parse::<u16>(), h.trim().parse::<u16>()) {
                (Ok(w), Ok(h)) if w > 0 && h > 0 => Some((w, h)),
                _ => None,
            }
        }
        _ => in_termica.then_some((10, 24)),
    }
}

/// Connects to the backend, starting it first if it is not running.
fn connect(debug: bool) -> io::Result<IpcStream> {
    if let Ok(s) = connect_ipc() {
        return Ok(s);
    }
    let backend = backend_path();
    let mut cmd = Command::new(&backend);
    cmd.args(debug.then_some("--debug"))
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null());
    detach_process(&mut cmd);
    let mut child = cmd
        .spawn()
        .map_err(|e| io::Error::other(format!("could not start {}: {e}", backend.display())))?;
    for _ in 0..100 {
        thread::sleep(Duration::from_millis(100));
        if let Ok(s) = connect_ipc() {
            return Ok(s);
        }
        if let Ok(Some(status)) = child.try_wait() {
            return Err(io::Error::other(format!(
                "whatsapp-backend exited ({status}), see ./.log"
            )));
        }
    }
    Err(io::Error::other(
        "whatsapp-backend did not start listening, see ./.log",
    ))
}

/// Forwards the backend's events to tx until the connection ends, and returns
/// the writing half.
fn start_reader(stream: &IpcStream, tx: &Sender<AppEvent>) -> io::Result<Box<dyn Write>> {
    let lines = BufReader::new(stream.try_clone()?).lines();
    let tx = tx.clone();
    thread::spawn(move || {
        for line in lines.map_while(Result::ok) {
            if let Ok(e) = serde_json::from_str(&line)
                && tx.send(AppEvent::Backend(e)).is_err()
            {
                return;
            }
        }
        let _ = tx.send(AppEvent::BackendGone);
    });
    Ok(Box::new(stream.try_clone()?))
}

/// Asks a running backend to stop and waits until it has.
fn stop() -> ExitCode {
    let Ok(mut s) = connect_ipc() else {
        eprintln!("whatsapp-backend is not running here");
        return ExitCode::FAILURE;
    };
    if let Err(e) = s.write_all(b"{\"cmd\":\"shutdown\"}\n") {
        eprintln!("Error: {e}");
        return ExitCode::FAILURE;
    }
    for _ in 0..100 {
        thread::sleep(Duration::from_millis(100));
        if connect_ipc().is_err() {
            println!("whatsapp-backend stopped");
            return ExitCode::SUCCESS;
        }
    }
    eprintln!("Error: whatsapp-backend did not stop");
    ExitCode::FAILURE
}

/// $WHATSAPP_BACKEND, else whatsapp-backend next to this program, else on PATH.
fn backend_path() -> PathBuf {
    if let Some(p) = env::var_os("WHATSAPP_BACKEND") {
        return p.into();
    }
    let bin = format!("whatsapp-backend{}", env::consts::EXE_SUFFIX);
    if let Ok(exe) = env::current_exe() {
        let p = exe.with_file_name(&bin);
        if p.exists() {
            return p;
        }
    }
    bin.into()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn image_mode_choice() {
        use Images::*;
        use ProtocolType as P;
        // Explicit choices win, also over termica.
        assert_eq!(image_mode(Some("Sixel"), true), Library(P::Sixel));
        assert_eq!(image_mode(Some(" kitty "), true), Library(P::Kitty));
        assert_eq!(image_mode(Some("iterm2"), false), Library(P::Iterm2));
        assert_eq!(image_mode(Some("halfblocks"), true), Library(P::Halfblocks));
        assert_eq!(image_mode(Some("direct"), false), Direct);
        // auto trusts the terminal's answer, also in termica.
        assert_eq!(image_mode(Some("auto"), true), Auto);
        assert_eq!(image_mode(Some("nonsense"), true), Auto);
        // Nothing chosen: termica gets direct placements, anything else keeps its answer.
        assert_eq!(image_mode(None, true), Direct);
        assert_eq!(image_mode(Some(""), true), Direct);
        assert_eq!(image_mode(None, false), Auto);
    }

    #[test]
    fn cell_size_choice() {
        assert_eq!(cell_size(None, true), Some((10, 24)), "termica can't report it");
        assert_eq!(cell_size(None, false), None, "elsewhere the terminal answers");
        assert_eq!(cell_size(Some("8x16"), true), Some((8, 16)), "an explicit size wins");
        assert_eq!(cell_size(Some(" 12X30 "), false), Some((12, 30)));
        assert_eq!(cell_size(Some("nonsense"), true), None, "no guess for a bad value");
        assert_eq!(cell_size(Some("0x20"), false), None);
        assert_eq!(cell_size(Some("10x"), false), None);
    }
}
