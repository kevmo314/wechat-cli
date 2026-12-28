# wechat-cli

English | [简体中文](README.zh-CN.md)

A standalone Go terminal client for personal WeChat messages. Run `wechat` to open the TUI, or use individual CLI commands. It connects directly through the native protocol; no WeChat desktop app or bridge service is required. The original [bot backend](docs/ilink.md) remains available with `--backend ilink`.

![WeChat TUI showing pinned chats, unread counts, replies, links, and inline translation](docs/images/tui.png)

*Actual TUI rendered with fictional conversations in offline mode.*

## Install

```sh
go install github.com/kevmo314/wechat-cli/cmd/wechat@latest
```

Then log in by scanning the QR code with your phone, and open the client:

```sh
wechat --profile tablet login
wechat --profile tablet
```

Run `wechat --help` for the other commands. Prebuilt binaries are on the [Releases](https://github.com/kevmo314/wechat-cli/releases) page.

## Mini program support

<img src="docs/images/miniprogram.png" width="330" alt="A coffee shop's menu running in the browser through wechat miniprogram run">

*Manner Coffee's mini program, opened with `wechat miniprogram run`.*

For more details, run `wechat miniprogram`.

## Background service

WeChat only permits fetching about the last 24 hours of message history. To periodically fetch messages and keep your history up to date, enable the background service with `wechat install`.

## Go package

The client is also a library: import [`github.com/kevmo314/wechat-cli/pkg/wechat`](pkg/wechat).
