# wechat-cli

English | [简体中文](README.zh-CN.md)

A standalone Go terminal client for personal WeChat messages. Run `wechat` to open the TUI, or use individual CLI commands. It connects directly through the native protocol; no WeChat desktop app or bridge service is required. The original [bot backend](docs/ilink.md) remains available with `--backend ilink`.

![WeChat TUI showing pinned chats, unread counts, replies, links, and inline translation](docs/images/tui.png)

*Actual TUI rendered with fictional conversations in offline mode.*

## Install

```sh
go install github.com/kevmo314/wechat-cli/cmd/wechat@latest
```

Or install from [releases](https://github.com/kevmo314/wechat-cli/releases), no Go needed.

Then log in by scanning the QR code with your phone, and open the client:

```sh
wechat --profile tablet login
wechat --profile tablet
```

Run `wechat --help` for the other commands.

## Importing your data

WeChat encrypts its desktop databases. This project can't help decrypt them. Tencent has filed DMCA takedown notices against decryption tools, including [wechat-decrypt](https://github.com/github/dmca/blob/master/2026/07/2026-07-13-wechat-3.md) and [wechat-cli](https://github.com/github/dmca/blob/master/2026/07/2026-07-27-wechat-4.md).

If you already have a decrypted copy of your WeChat 4.x desktop data, import it into the matching native profile:

```sh
wechat --profile tablet import /path/to/db_storage
wechat --profile tablet history --limit 20
```

Use the same profile you used to log in. Without a saved login, run `wechat import --self wxid_your_id /path/to/db_storage` and browse with `wechat history`.

The importer reads SQLite files in place and adds messages and contact names to your private local archive. It skips duplicates and leaves the originals unchanged. You can also pass a single `message_0.db` file, but some chats may need the contact or session database to identify them. Media files and unread counts are omitted.

## Mini program support

<img src="docs/images/miniprogram.png" width="330" alt="A coffee shop's menu running in the browser through wechat miniprogram run">

*Manner Coffee's mini program, opened with `wechat miniprogram run`.*

For more details, run `wechat miniprogram`.

## Background service

WeChat only permits fetching about the last 24 hours of message history. To periodically fetch messages and keep your history up to date, enable the background service with `wechat install`.

## Go package

The client is also a library: import [`github.com/kevmo314/wechat-cli/pkg/wechat`](pkg/wechat).
