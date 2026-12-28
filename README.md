# wechat-cli

A standalone Go terminal client for personal WeChat messages. Run `wechat` to open the TUI, or use individual CLI commands. It connects directly through the native protocol; no WeChat desktop app or bridge service is required. The original [bot backend](docs/ilink.md) remains available with `--backend ilink`.

![WeChat TUI showing pinned chats, unread counts, replies, links, and inline translation](docs/images/tui.png)

*Actual TUI rendered with fictional conversations in offline mode.*

## Install

```sh
go install github.com/kevmo314/wechat-cli/wechat@latest
```

Then log in by scanning the QR code with your phone, and open the client:

```sh
wechat --profile tablet login
wechat --profile tablet
```

Run `wechat --help` for the other commands. Prebuilt binaries are on the [Releases](https://github.com/kevmo314/wechat-cli/releases) page.

## Mini program support

![A coffee shop's menu running in the browser through wechat miniprogram run](docs/images/miniprogram.png)

*Manner Coffee's mini program, opened with `wechat miniprogram run`.*

For more details, run `wechat miniprogram`.

## Background service

```sh
wechat install                 # poll every minute
wechat install --interval 5m   # change the interval
wechat uninstall               # keeps the login and archive
```

`install` creates and starts a systemd user service on Linux or a launchd agent on macOS (not yet tested on a Mac). It polls the profile selected when you ran it; there is one service per user, and installing again replaces it. The service runs the binary at its current path, so reinstall if you move it. Windows is not supported; run `wechat daemon` yourself instead.

The daemon takes the reader lock only while fetching, so the TUI and other commands work alongside it, and it skips polls while they synchronize. An open TUI therefore still receives messages itself. Errors are retried with increasing delays of up to 30 minutes (or the poll interval, if longer), including after an expired login. Logs contain message counts, not message text. On Linux, the service stops when you log out of the computer unless you run `loginctl enable-linger`.
