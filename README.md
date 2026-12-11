# Chatterm

![Go 1.26](https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&logo=go&logoColor=white)
![whatsmeow](https://img.shields.io/badge/WhatsApp-whatsmeow-25D366?style=flat-square&logo=whatsapp&logoColor=white)
![Status](https://img.shields.io/badge/status-alpha-orange?style=flat-square)
![License](https://img.shields.io/badge/license-MIT-blue?style=flat-square)

WhatsApp in your terminal: read and send messages and view images without a browser, Electron or the phone app.

The WhatsApp side is a Go backend built on [whatsmeow](https://github.com/tulir/whatsmeow); the interface is Go with [Bubble Tea](https://github.com/charmbracelet/bubbletea). `chatterm-backend` runs in the background and `chatterm` connects to it over a Unix socket (`backend.sock`, JSON lines, protocol in `internal/ipc`). It links as a device through WhatsApp's multi-device API, so your phone doesn't need to stay online. This is an alpha: core messaging and images work, but expect rough edges. Bug reports are welcome.

## Features

- **Three panels.** Chat list on the left, messages on the right, input at the bottom. `Tab` switches between them.
- **Chat order.** Chats are sorted like on your phone: pinned chats (📌) first, the most recently pinned on top, then all others by their latest activity. Pinning or unpinning on your phone updates the list live.
- **Search.** `/` or `Ctrl+F` filters chats by name or number.
- **Several services.** With WhatsApp and Teams both connected, each chat is marked `[W]` or `[T]`, and `f` in the chat list shows one service at a time (all, then each service in turn).
- **Message yourself.** The list always has a chat with your own number, shown as "*Your name* (You)", for notes and links. Search for `you` to find it.
- **Deleted messages.** Messages the sender deletes stay in the history, shown in red with a `deleted` tag. If the original never arrived, a red "This message was deleted" placeholder is shown instead.
- **Edited messages.** Edits made on a phone show up live, with an `edited` tag. Press `h` in the message panel to show every earlier version above the current text. To edit one of your own messages, select it and press `e`: change the text and press Enter. WhatsApp allows this for 15 minutes after sending.
- **Replies and reactions.** In the message panel, `k`/`j` select a message: `r` replies to it, `+` reacts with an emoji (send an empty reaction to remove yours). Replies show the quoted message above them; reactions show under the message they belong to.
- **Send images and files.** Type `/file <path>` in the input. JPEG and PNG go as images, anything else as a document (up to 100 MB).
- **Read receipts.** Opening a chat marks its new messages as read on your phone and shows the sender blue ticks. Turn this off under Settings (`s` in the chat list).
- **Runs in the background.** Quitting the TUI leaves the Chatterm backend running, so messages keep arriving, with desktop notifications. The next start opens instantly with everything up to date. `chatterm --stop` stops the backend.
- **Images, stickers and GIFs.** Received images, stickers and GIFs download by themselves and show inline: as real images in terminals with sixel, kitty or iTerm2 graphics, and as colored half blocks in any other true-color terminal. Stickers and GIFs show their first frame; GIFs need `ffmpeg` for that and show a small preview without it.

## First launch

A QR code appears in the app. On your phone, open WhatsApp, go to **Linked Devices → Link a Device** and scan it. The app connects and loads your chat history; from then on it connects by itself.

## Microsoft Teams (optional)

Chatterm can show your Teams chats next to WhatsApp. Teams is off until you give it an app to sign in with, because Microsoft requires every client to be registered:

1. In the [Entra admin center](https://entra.microsoft.com) go to **App registrations → New registration**. Choose "Accounts in any organizational directory" (or only your tenant), and no redirect URI.
2. Under **Authentication**, turn on **Allow public client flows**.
3. Under **API permissions → Microsoft Graph → Delegated**, add `Chat.ReadWrite`, `ChatMessage.Send`, `User.Read` and `offline_access`. Some organizations need an administrator to grant consent.
4. Start the backend with the application (client) ID:

```sh
export CHATTERM_TEAMS_CLIENT_ID=<application ID>
export CHATTERM_TEAMS_TENANT=<tenant ID or domain>   # optional, default "organizations"
./run.sh
```

The backend reads these variables when it starts, so stop a running one first (`chatterm --stop`, or `./run.sh --stop`). On Windows PowerShell use `$env:CHATTERM_TEAMS_CLIENT_ID = "<application ID>"`.

Every service that is not linked yet has its own screen, and Tab switches between them: Teams is not hidden behind the WhatsApp QR code. To run Teams alone, without WhatsApp, set `CHATTERM_PROVIDERS=teams` (`wa,teams` is the default once a client ID is set).

The first start shows an address and a code instead of a QR code: open the address in any browser, enter the code and sign in. The session is kept in `teams-token.json` in the app folder. If Microsoft ends it, the backend stops like it does for WhatsApp, and the next start asks you to sign in again.

What works: reading and sending messages, replies (with the quote), reactions, editing your own messages and marking chats as read. What doesn't yet: sending files, pictures and GIFs (they show as `[Image]`), pinned chats, channels (only chats), and personal Microsoft accounts (Graph doesn't offer chats for them). New messages are found by polling every few seconds, since a desktop app has no public address for Microsoft to call. A chat that is not among the most recent ones may show a new message a little later than the busy ones.

## Build and run

You need Go 1.26+ and gcc (for SQLite). `run.sh` installs them for your distro, builds and starts the app:

```sh
./run.sh --install arch   # or debian, fedora, opensuse
./run.sh
```

Or by hand:

```sh
go build -o chatterm-backend ./cmd/chatterm-backend
go build -o chatterm ./cmd/chatterm
./chatterm
go test ./...
```

## Layout

Everything is Go, in one module:

| Path | Contents |
|------|----------|
| `cmd/chatterm-backend` | Background process: whatsmeow session, message store, IPC server |
| `cmd/chatterm` | Bubble Tea + Lip Gloss frontend (model, view, image drawing, backend connection) |
| `internal/provider` | The `Provider` interface a chat service implements (capabilities, lifecycle, sending), the namespaced chat IDs (`wa:<JID>`) and the supervisor that runs the providers |
| `internal/teams` | The Microsoft Teams provider: device code sign-in, Microsoft Graph client, polling |
| `internal/client` | The WhatsApp provider: owns the whatsmeow client and feeds its events into the application state; sending, media, receipts, notifications |
| `internal/db` | SQLite message store |
| `internal/ipc` | JSON-lines protocol between backend and TUI |
| `internal/state` | Shared application state |
| `internal/types` | Types shared by the packages |

The app keeps its files in the folder it's started from (the project folder with `run.sh`):

| File | Contents |
| --- | --- |
| `whatsapp.db` | Login session |
| `messages.db` | Chat history and edit history |
| `media_cache/` | Downloaded images |
| `.log` | Log, moved to `.log.1` once it passes 5 MB. Message text is only logged with `--debug` |

These files are readable by your user only.

If the backend isn't running, `chatterm` starts it: it looks next to itself, on `PATH`, or at `$CHATTERM_BACKEND`. The backend keeps running after you quit; stop it with `chatterm --stop` (or `./run.sh --stop`). `./run.sh --build` stops it for you, so the new build is used. Options: `--debug` writes debug details to the log, `--version` prints the version, `--help` lists the options.

If you remove this device on your phone, the backend stops and the app shows a new QR code to link it again.

To log out, run `./run.sh --logout` or delete `whatsapp.db`, then start the app again.

Releases: push a version tag (`git tag v0.1.0 && git push origin v0.1.0`). The release workflow runs the tests and publishes a GitHub release. Tags with a `-` (`v0.2.0-beta.1`) become pre-releases.

### Images in other terminals

The terminal is asked which graphics protocol it supports. Where that answer is wrong, set it yourself:

| Variable | Values | Effect |
| --- | --- | --- |
| `CHATTERM_IMAGES` | `auto`, `kitty`, `direct`, `sixel`, `iterm2`, `halfblocks` | How pictures are drawn. `kitty` uses Unicode placeholders (kitty, Ghostty); `direct` uses plain Kitty placements, for terminals that draw Kitty graphics but not placeholders. `auto` trusts the terminal |
| `CHATTERM_CELL` | `WxH`, e.g. `10x24` | The size of a terminal cell in pixels, which gives pictures their shape. Needed where the terminal can't report it |

In termica (it sets `TERMICA=1`) both are chosen for you: `direct`, and a 10x24 cell. ConPTY hides the terminal's answers there, so detection would pick Sixel, which termica can't draw. If your font gives another cell size, set `CHATTERM_CELL`.

## Controls

| Input | Action |
| --- | --- |
| Tab | Switch between panels |
| j / ↓, k / ↑ | Move down / up (in the message panel: select a message) |
| r / + | Reply to / react to the selected message (message panel) |
| /file &lt;path&gt; | Send an image or file (input) |
| Enter | Open a chat, or send the message in the input |
| / or Ctrl + F | Search chats (Enter opens, Tab keeps the filter, Esc clears it) |
| g / G | Jump to top / bottom |
| PgUp / PgDn | Scroll a page (also Ctrl + U / Ctrl + D in the message panel) |
| s | Settings: Space toggles read receipts (chat list) |
| e | Edit the selected message, if it's yours (message panel) |
| h | Show / hide the edit history of edited messages (message panel) |
| Mouse wheel | Scroll messages or move through the chat list |
| Ctrl + W | Delete the last word (input) |
| Ctrl + U / Ctrl + K | Delete to the start / end of the line (input) |
| Ctrl + A / Ctrl + E | Move the cursor to the start / end (input) |
| Esc | Go back, clear the selection, or cancel a reply, reaction or edit |
| q | Quit |

## License

Copyright (c) 2026 StarGames2025

Chatterm is open source under the [MIT License](LICENSE). It is not affiliated with WhatsApp or Meta.
