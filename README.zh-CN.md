# wechat-cli

[English](README.md) | 简体中文

一个用 Go 编写的独立终端客户端，用于收发个人微信消息。运行 `wechat` 即可打开终端界面（TUI），也可以单独使用各个命令。它通过微信原生协议直接连接，无需安装微信桌面版，也不需要任何中转服务。原有的[机器人后端](docs/ilink.md)仍可通过 `--backend ilink` 使用。

![微信终端界面，显示置顶聊天、未读数、回复、链接和内嵌翻译](docs/images/tui.png)

*离线模式下的真实终端界面，聊天内容均为虚构。*

## 安装

```sh
go install github.com/kevmo314/wechat-cli/cmd/wechat@latest
```

或者从 [Releases](https://github.com/kevmo314/wechat-cli/releases) 下载安装，无需 Go。

然后用手机扫描二维码登录，并打开客户端：

```sh
wechat --profile tablet login
wechat --profile tablet
```

运行 `wechat --help` 查看其他命令。

## 导入你的数据

微信桌面版会加密本地数据库，本项目无法协助解密。腾讯曾针对解密工具提交 DMCA 下架通知，例如 [wechat-decrypt](https://github.com/github/dmca/blob/master/2026/07/2026-07-13-wechat-3.md) 和 [wechat-cli](https://github.com/github/dmca/blob/master/2026/07/2026-07-27-wechat-4.md)。

如果你已有微信桌面版 4.x 的已解密数据副本，请使用与登录时相同的配置导入：

```sh
wechat --profile tablet import /path/to/db_storage
wechat --profile tablet history --limit 20
```

如果没有保存登录信息，可运行 `wechat import --self wxid_your_id /path/to/db_storage`，然后用 `wechat history` 查看。

导入器以只读方式打开 SQLite 文件，将消息和联系人名称写入本地存档，跳过重复记录。也可直接传入单个 `message_0.db` 文件，但部分会话需要联系人库或会话库才能识别。不会导入媒体文件或未读计数。

## 小程序支持

<img src="docs/images/miniprogram.png" width="330" alt="通过 wechat miniprogram run 在浏览器中运行的咖啡店菜单">

*用 `wechat miniprogram run` 打开的 Manner Coffee 小程序。*

更多信息请运行 `wechat miniprogram`。

## 后台服务

微信只允许获取最近约 24 小时的消息记录。如需定期获取消息并让聊天记录保持最新，请运行 `wechat install` 启用后台服务。

## Go 包

本客户端也可以作为库使用：导入 [`github.com/kevmo314/wechat-cli/pkg/wechat`](pkg/wechat) 即可。
