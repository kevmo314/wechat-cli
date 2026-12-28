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

## 小程序支持

<img src="docs/images/miniprogram.png" width="330" alt="通过 wechat miniprogram run 在浏览器中运行的咖啡店菜单">

*用 `wechat miniprogram run` 打开的 Manner Coffee 小程序。*

更多信息请运行 `wechat miniprogram`。

## 后台服务

微信只允许获取最近约 24 小时的消息记录。如需定期获取消息并让聊天记录保持最新，请运行 `wechat install` 启用后台服务。

## Go 包

本客户端也可以作为库使用：导入 [`github.com/kevmo314/wechat-cli/pkg/wechat`](pkg/wechat) 即可。
