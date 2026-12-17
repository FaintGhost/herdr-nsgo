<p align="center">
  <img src="assets/Icon.png" alt="herdr-nsgo" width="112" height="112" />
</p>

<h1 align="center">herdr-nsgo</h1>

<p align="center">简体中文 · <a href="README.en.md">English</a></p>

<p align="center">
  开发机上的 AI 会话，在手机上接着管。<br>
  <a href="https://github.com/herdr-dev/herdr">herdr-core</a> 的开源客户端，纯 Go + NSGo 编写。已发布 Android 安装包，iOS、macOS、Linux 和 Windows 可<a href="#从源码构建">从源码构建</a>。
</p>

<p align="center">
  <a href="https://faintghost.github.io/herdr-nsgo/"><b>官网与在线演示</b></a>
</p>

<p align="center">
  <a href="https://github.com/FaintGhost/herdr-nsgo/releases/latest"><img src="https://img.shields.io/github/v/release/FaintGhost/herdr-nsgo?label=%E4%B8%8B%E8%BD%BD&color=0d7a5f" alt="下载最新版" /></a>
  <a href="https://github.com/FaintGhost/herdr-nsgo/actions/workflows/release.yml"><img src="https://github.com/FaintGhost/herdr-nsgo/actions/workflows/release.yml/badge.svg" alt="Build & Release" /></a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="site/img/desk-dark.webp">
    <img src="site/img/desk-light.webp" alt="宽屏界面：左边是会话列表和待批准的请求，右边是 Claude Code 的对话" width="860">
  </picture>
</p>

herdr-nsgo 连到你每台电脑上的 herdr-core，把 **Claude Code、Codex、Gemini（Antigravity）和 Pi / OMP** 的会话变成能读的对话。权限请求一点就批，需要时切进真终端。

## 能做什么

<table>
<tr>
<td width="33%" valign="top">
<picture><source media="(prefers-color-scheme: dark)" srcset="site/img/chat-dark.webp"><img src="site/img/chat-light.webp" alt="对话页"></picture>
<p><b>对话看得清</b><br>回复、思考过程、读过的文件和改动按步骤整理好。直接发消息、切模型和思考强度，支持 /命令和图片。聊天和真终端一键切换。</p>
</td>
<td width="33%" valign="top">
<picture><source media="(prefers-color-scheme: dark)" srcset="site/img/inbox-dark.webp"><img src="site/img/inbox-light.webp" alt="待办页"></picture>
<p><b>等你的，一处看全</b><br>权限请求、等你回答的问题、出错的会话和刚做完的任务集中在待办里。权限请求可以直接允许或拒绝，按之前会再确认一次状态。</p>
</td>
<td width="33%" valign="top">
<picture><source media="(prefers-color-scheme: dark)" srcset="site/img/home-dark.webp"><img src="site/img/home-light.webp" alt="首页"></picture>
<p><b>几台电脑，一个列表</b><br>同时连多台机器，同一台机器不会重复显示，能直连就直连。和电脑上的 Herdr 共用会话，子终端挂在主会话下面。</p>
</td>
</tr>
</table>

- **信号差也快**：远端先压缩再发，打开 Claude Code 对话只要一次来回（两者都需要远端有 `python3`，没有时按普通方式连接），断线后自动重连。
- **四套主题**：每套都有亮暗两版，可以跟随系统。另有四套终端配色和几款等宽字体。
- **连接安全**：通过 SSH 连接。App 生成 ed25519 密钥并存进系统密钥库（系统没有密钥库时改存本机加密文件，设置里会提示），首次连接一台主机时先显示它的指纹，你确认后才连上并记住；测试连接时也会显示指纹供核对。
- **自动更新**：Android 版在 App 里就能检查更新，安装包带签名校验，配置都会保留。

## 上手

1. **在电脑上运行 herdr-core**：装好 [herdr](https://github.com/herdr-dev/herdr)，让 `hc` 在后台运行，并确认手机能通过 Tailscale 或局域网 SSH 连到这台电脑。
2. **授权 App 的公钥**：复制 App 给的 `authorized_keys` 命令，到电脑终端里执行，以后就不用输密码。也可以直接填 SSH 密码。
3. **填地址，开始看**：填上主机地址就能看到这台机器上的全部会话。可以添加多台。

连不上时，App 的引导页里有排障清单：确认网络连通、SSH 已开启，以及非交互式 SSH 的 `PATH` 里能找到 `hc`。

## 下载

- **Android**：在[发布页](https://github.com/FaintGhost/herdr-nsgo/releases/latest)下载 `herdr-nsgo-*-android-arm64.apk`。以后在「设置 → 检查更新」里原地升级。
- **iOS、macOS、Linux 和 Windows**：目前没有发布安装包，需要从源码构建，见下面。

## 从源码构建

使用 Go 1.27.5 和 NSGo v0.6.0。

```sh
go tool nsgo dev                                          # 桌面端热重载预览
go tool nsgo build -target android_arm64 -output dist     # Android，不需要 Android SDK 或 Gradle
go tool nsgo build -target macos_arm64 -output dist       # macOS
go test -race ./...                                       # 全量测试
```

其他平台换一个 `-target` 即可，例如 `ios`、`linux_x64`、`windows_x64`。

## 文档

- [官网](https://faintghost.github.io/herdr-nsgo/)：功能介绍和可以点的手机演示。
- [docs/development.md](docs/development.md)：测试、消息投递回归、发版流程、官网和代码结构。
- [docs/multiplexer-sessions.md](docs/multiplexer-sessions.md)：接入 tmux 和 Zellij 会话的行为约定。
- [docs/agent-tui-contract.md](docs/agent-tui-contract.md)：App 依赖的各 Agent 终端界面文字和按键，Agent 升级后按它核对。
- [DESIGN.md](DESIGN.md)：设计系统，包括配色、布局和组件规则（英文）。

## 许可证

以 [MIT 许可证](LICENSE) 开源。用到的框架、库、图标和字体各有自己的许可证，见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
