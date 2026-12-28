# wechat-cli

A standalone Go terminal client for personal WeChat messages. Run `wechat` to open the TUI, or use individual CLI commands. It connects directly through the native protocol; no WeChat desktop app or bridge service is required. The original [bot backend](docs/ilink.md) remains available with `--backend ilink`.

![WeChat TUI showing pinned chats, unread counts, replies, links, and inline translation](docs/images/tui.png)

*Actual TUI rendered with fictional conversations in offline mode.*

**Experimental:** tablet login and message sync have been tested, with the other clients remaining signed in on the tested account. Desktop login may replace another desktop session. The phone profile has passed QR request/poll tests; full phone login remains untested and may replace your phone session.

## Install

With Go 1.25 or newer:

```sh
go install github.com/kevmo314/wechat-cli@latest
# Go names the binary after the module; the examples below call it wechat.
mv "$(go env GOPATH)/bin/wechat-cli" "$(go env GOPATH)/bin/wechat"
```

Make sure `$(go env GOPATH)/bin` is in your `PATH`. You can also download a Linux, macOS, or Windows binary for amd64 or arm64 from [Releases](https://github.com/kevmo314/wechat-cli/releases).

## Login

```sh
# Scan the terminal QR and approve on your phone.
wechat --profile tablet login
wechat --profile tablet
```

Choose `--profile phone`, `--profile tablet`, or `--profile desktop`. Each profile keeps separate credentials. The TUI remembers your selected profile and lets you change it with Ctrl+P. Existing tablet state in `~/.config/wechat-tablet` is recognized. Global flags precede the command.

`wechat login --profile tablet` selects the same account directory as `wechat --profile tablet login`. Without a profile flag, `login` uses desktop. If matching saved profiles exist in multiple directories, the CLI reports the paths instead of choosing one silently. Select the intended session and its archive with `wechat --config-dir DIR --profile desktop status` (or `read` / `tui`); existing files are preserved.

The terminal QR uses explicit black-on-white colors. Server PNG/JPEG QR images are scanned and rerendered as terminal blocks. `login --qr login.png` also saves an image; `login --url` prints only the login URL; `login --resume` resumes an unexpired attempt. Logging in again replaces the saved session after approval; until then the old one is kept. New-device phone/LAN verification challenges are detected but not implemented.

An expired session renews itself from the key saved at login, without another QR code. If the server refuses the renewal, for example after another login replaced this one, run `login` again.

## Mini program support

![A coffee shop's menu running in the browser through wechat miniprogram run](docs/images/miniprogram.png)

*Manner Coffee's mini program, opened with `wechat miniprogram run`.*

```sh
wechat miniprogram search --query 咖啡
wechat miniprogram recent
wechat miniprogram info --app wx0123456789abcdef
wechat miniprogram run --app wx0123456789abcdef
wechat miniprogram open --app wx0123456789abcdef
wechat miniprogram fetch --app wx0123456789abcdef --output ./code
wechat miniprogram login --app wx0123456789abcdef
```

`open` sends a card to File Transfer (or `--to ID`) to tap on your phone; `--page` opens a specific page.

`run` opens the mini program in your browser, on WeChat's own base library, until you press Ctrl+C. It signs in as you when the program asks, unless you pass `--no-login`. **Anything you do there is real.** The page asks before sending a request whose address looks like an order or payment, but it cannot recognize every one.

- **Saved data:** programs keep their settings and their own sign-ins in one file, with a section per program, like a cookie jar. The default is `native/miniprograms.json` in the profile; use `--jar FILE` for another. Treat it like a password file. It starts empty and is separate from your phone, so programs may ask you to accept their terms again.
- **Location:** not shared unless you pass `--location LAT,LNG`.
- **Isolation:** the program runs on its own local address and cannot read the page around it, your WeChat session, or other programs' data. Its requests go through the CLI, which only contacts servers on the program's registered list. It can still load images from any HTTPS address, as on a phone.
- **Not supported yet:** payment, saving files, phone number sharing, maps, video, camera, uploads, downloads, sockets, cloud functions, programs split into separately downloaded packages, and games. Tested with Chrome on Linux.

To use one from a script, call its server directly: `fetch` unpacks the released code so you can see which requests it makes, `info` lists the servers it may call, and `login` prints the code that `wx.login` would return. **Treat that code like a password.** It works once, expires quickly, and signs its holder in to that mini program as you. Each program's server API is different and private to its developer. WeChat Pay is not implemented.

These commands use [undocumented requests](docs/native-protocol.md) and may stop working. `search`, `recent` and `info` accept `--json`.

## Background service

```sh
wechat install                 # poll every minute
wechat install --interval 5m   # change the interval
wechat uninstall               # keeps the login and archive
```

`install` creates and starts a systemd user service on Linux or a launchd agent on macOS (not yet tested on a Mac). It polls the profile selected when you ran it; there is one service per user, and installing again replaces it. The service runs the binary at its current path, so reinstall if you move it. Windows is not supported; run `wechat daemon` yourself instead.

The daemon takes the reader lock only while fetching, so the TUI and other commands work alongside it, and it skips polls while they synchronize. An open TUI therefore still receives messages itself. Errors are retried with increasing delays of up to 30 minutes (or the poll interval, if longer), including after an expired login. Logs contain message counts, not message text. On Linux, the service stops when you log out of the computer unless you run `loginctl enable-linger`.
