# wechat-cli

A standalone Go terminal client for personal WeChat messages. Run `wechat` to open the TUI, or use individual CLI commands. It connects directly through the native protocol; no WeChat desktop app or bridge service is required. The original bot backend remains available with `--backend ilink`.

![WeChat TUI showing pinned chats, unread counts, replies, links, and inline translation](docs/images/tui.png)

*Actual TUI rendered with fictional conversations in offline mode.*

**Experimental:** tablet login and message sync have been tested, with the other clients remaining signed in on the tested account. Desktop login may replace another desktop session. The phone profile has passed QR request/poll tests; full phone login remains untested and may replace your phone session.

## Build and login

Download a Linux, macOS, or Windows binary for amd64 or arm64 from [Releases](https://github.com/kevmo314/wechat-cli/releases), or build with Go 1.25 or newer. Pushing a `vX.Y.Z` tag publishes a release.

```sh
go build -o bin/wechat .
# Scan the terminal QR and approve on your phone.
./bin/wechat --profile tablet login
./bin/wechat --profile tablet
```

Choose `--profile phone`, `--profile tablet`, or `--profile desktop`. Each profile keeps separate credentials. The TUI remembers your selected profile and lets you change it with Ctrl+P. Existing tablet state in `~/.config/wechat-tablet` is recognized. Global flags precede the command.

`wechat login --profile tablet` selects the same account directory as `wechat --profile tablet login`. Without a profile flag, `login` uses desktop. If matching saved profiles exist in multiple directories, the CLI reports the paths instead of choosing one silently. Select the intended session and its archive with `wechat --config-dir DIR --profile desktop status` (or `read` / `tui`); existing files are preserved.

The terminal QR uses explicit black-on-white colors. Server PNG/JPEG QR images are scanned and rerendered as terminal blocks. `login --qr login.png` also saves an image; `login --url` prints only the login URL; `login --resume` resumes an unexpired attempt. Logging in again replaces the saved session after approval; until then the old one is kept. New-device phone/LAN verification challenges are detected but not implemented.

An expired session renews itself from the key saved at login, without another QR code. If the server refuses the renewal, for example after another login replaced this one, run `login` again.

## Terminal interface

The conversation list stays visible and the message box stays focused. Messages have compact sender/time labels and indented wrapped lines. Pinned chats are marked `PIN`; unread counts and terminal notifications indicate incoming messages. Viewed conversations send read-state updates while visible, focused, and scrolled to the bottom.

Reading on another signed-in phone, tablet, or desktop also clears the TUI's unread badges through the reported read boundary. Newer messages remain unread, and archived read controls are reapplied when restoring saved unread state.

The native message timestamp has whole-second precision. Messages in the same second are ordered by WeChat's server sequence within each conversation, when available. Old archives recover this sequence from their stored sync payloads; messages without sequence metadata retain arrival order.

| Action | Key |
| --- | --- |
| Switch chats | Up / Down |
| Scroll messages | PgUp / PgDn |
| Send | Enter or Ctrl+S |
| New line | Alt+Enter or Ctrl+J |
| Search / new chat | Ctrl+K / Ctrl+N |
| Select a message | Click it |
| Reply to selected message (latest incoming by default) | Ctrl+R or right-click |
| Cancel reply | Ctrl+X |
| View quoted original | Click its quoted preview |
| Open a link | Click the link or shared-link message |
| Translate / hide translation | Ctrl+T |
| Download attachment / view image | Ctrl+O, then select and Enter |
| Choose device profile | Ctrl+P |
| Contacts page | Alt+C, or Ctrl+G then C |
| Optional message details | Ctrl+E |
| Refresh / retry sync | Alt+S |
| Restore failed send | Ctrl+Y |
| Help / quit | Ctrl+G / Ctrl+Q |

Translations use WeChat's authenticated server API, with no separate translation account or API key. English is the default; use `tui --language zh_CN` to change it. Translations appear below the original and are cached privately. Deleted messages are marked and cannot be quoted or translated. Group names use contact and group-member data when available.

Images render as colored terminal blocks. Image and file downloads are supported; files up to 25 MB can be sent with `send --file`. Voice/video downloads and inline image/voice/video uploads are not implemented. On a remote terminal, opening a URL may require your terminal's Ctrl+click support. Quoted replies are implemented but have not yet been tested with a live send.

Drafts stay with each chat and clear immediately when submitted. Failed sends can restore their draft; interrupted sends are never automatically retried because delivery may be uncertain.

The Contacts page searches known contacts and chats by name, remark, alias, or ID. Tab cycles All / People / Groups / Pinned; Enter opens the selected chat. Ctrl+R edits the contact's WeChat remark (Enter saves, empty removes it); Ctrl+P pins or unpins the chat on WeChat. Esc returns to your draft. Changes require a connection and update the display after server acceptance. Contact lookup and an empty update request were tested live; actual remark/pin changes still need live confirmation. Adding/removing friends is not implemented.

## CLI commands

```sh
./bin/wechat status
./bin/wechat read --follow
./bin/wechat install
./bin/wechat history --limit 50
./bin/wechat contacts
./bin/wechat send --to RECIPIENT_ID --text 'Hello!'
./bin/wechat send --to RECIPIENT_ID --file report.pdf
./bin/wechat send --to RECIPIENT_ID --text 'Reply' --reply-to MESSAGE_ID
./bin/wechat wait --timeout 60s --json
./bin/wechat wait --from RECIPIENT_ID --json
./bin/wechat attachment --id MESSAGE_ID --preview
./bin/wechat translate --text '你好，世界' --lang en
./bin/wechat translate --id MESSAGE_ID --lang en
./bin/wechat mark-read --to RECIPIENT_ID
./bin/wechat tui --offline
```

Use `--help` on a command for options. `wait` returns the next new incoming message and works alongside the TUI by observing its sync journal. With no reader running, it performs sync itself. A timeout exits unsuccessfully. `read` drains available sync pages; `--follow` continues polling. `read --json` and `history` emit one message per JSON line.

**History scope:** WeChat's server returned only about the last 24 hours of messages in testing, even when given an older sync cursor. Messages that arrive while nothing is synchronizing for longer than that cannot be fetched later, so install the background service to keep a complete archive. `history` reads only this CLI's archive. Phone migration/backup and official desktop database import are not implemented.

## Mini programs

```sh
./bin/wechat miniprogram search --query 咖啡
./bin/wechat miniprogram recent
./bin/wechat miniprogram info --app wx0123456789abcdef
./bin/wechat miniprogram run --app wx0123456789abcdef
./bin/wechat miniprogram open --app wx0123456789abcdef
./bin/wechat miniprogram fetch --app wx0123456789abcdef --output ./code
./bin/wechat miniprogram login --app wx0123456789abcdef
```

`open` sends a card to File Transfer (or `--to ID`) to tap on your phone; `--page` opens a specific page.

`run` opens the mini program in your browser, on WeChat's own base library, until you press Ctrl+C. It signs in as you when the program asks, unless you pass `--no-login`. **Anything you do there is real.** The page asks before sending a request whose address looks like an order or payment, but it cannot recognize every one.

- **Saved data:** programs keep their settings and their own sign-ins in one file, with a section per program, like a cookie jar. The default is `native/miniprograms.json` in the profile; use `--jar FILE` for another. Treat it like a password file. It starts empty and is separate from your phone, so programs may ask you to accept their terms again.
- **Location:** not shared unless you pass `--location LAT,LNG`.
- **Isolation:** the program runs on its own local address and cannot read the page around it, your WeChat session, or other programs' data. Its requests go through the CLI, which only contacts servers on the program's registered list. It can still load images from any HTTPS address, as on a phone.
- **Not supported yet:** payment, phone number sharing, maps, video, camera, uploads, downloads, sockets, cloud functions, programs split into separately downloaded packages, and games. Tested with Chrome on Linux.

To use one from a script, call its server directly: `fetch` unpacks the released code so you can see which requests it makes, `info` lists the servers it may call, and `login` prints the code that `wx.login` would return. **Treat that code like a password.** It works once, expires quickly, and signs its holder in to that mini program as you. Each program's server API is different and private to its developer. WeChat Pay is not implemented.

These commands use undocumented requests and may stop working. `search`, `recent` and `info` accept `--json`.

## Background service

```sh
./bin/wechat install                 # poll every minute
./bin/wechat install --interval 5m   # change the interval
./bin/wechat uninstall               # keeps the login and archive
```

`install` creates and starts a systemd user service on Linux or a launchd agent on macOS (not yet tested on a Mac). It polls the profile selected when you ran it; there is one service per user, and installing again replaces it. The service runs the binary at its current path, so reinstall if you move it. Windows is not supported; run `wechat daemon` yourself instead.

The daemon takes the reader lock only while fetching, so the TUI and other commands work alongside it, and it skips polls while they synchronize. An open TUI therefore still receives messages itself. Errors are retried with increasing delays of up to 30 minutes (or the poll interval, if longer), including after an expired login. Logs contain message counts, not message text. On Linux, the service stops when you log out of the computer unless you run `loginctl enable-linger`.

## State and concurrency

State defaults to `~/.config/wechat-cli` on Linux, respecting `XDG_CONFIG_HOME`. Native state lives in its `native/` subdirectory, separately from existing iLink state. Credentials and approval grants are plaintext, private files (`0600` in `0700` directories). Do not share the config directory or sync journals.

All sync commands, including unknown types, are archived under `native/batches/` before the cursor is committed. `history` deduplicates messages by account and message ID. If output is interrupted after a cursor commit, inspect `history` to recover the archived messages. Files are written atomically and synced to disk.

Only one reader/login/logout process can run per config directory. Sending can run alongside a reader; account updates are serialized. Multiple processes do not provide additional desktop sessions.

```sh
# Global flags must precede the command.
./bin/wechat --config-dir ~/.config/wechat-work login
./bin/wechat --config-dir ~/.config/wechat-work read --follow
./bin/wechat logout
```

`logout` deletes local credentials and cursor but retains the archive. It does not remotely revoke the device authorization; manage that on your phone. It also does not restore a desktop session displaced during login.

## Protocol and validation

The Go implementation verifies MMTLS server signatures and encrypted records, then uses encrypted native protobuf calls for QR request/poll, phone-grant authentication, sync, and text sends. Profiles were investigated using the official Linux 4.1.13.26 client and Android 8.0.79 APK. There is no insecure signature-verification switch. Request notice checksums currently use zero; the tested server accepted QR, authentication, and sync requests, but compatibility with other accounts/builds is not established.

See [native protocol findings](docs/native-protocol.md) for the inspected official binary, route IDs, protocol references, and live validation limits. See [iLink usage](docs/ilink.md) for the original bot backend. This is an independent client, not an official Tencent product.

```sh
go test -race ./...
go vet ./...
```

Tests cover authenticated transport records, encrypted business fixtures, phone approval/challenge handling, cursor merge/reset, send-receipt identity matching, unknown sync payload retention, private archive permissions, replay deduplication, and separation from bot credentials. Existing iLink HTTP and QR image/rendering tests remain in place. Live tests verified desktop and tablet QR login, account synchronization, and server acceptance of one user-authorized outgoing tablet text message.
