<p align="center">
  <img src="assets/Icon.png" alt="herdr-nsgo App Icon" width="128" height="128" style="border-radius: 28px;" />
</p>

<h1 align="center">herdr-nsgo</h1>

<p align="center">
  <strong>纯 Go + NSGo 原生跨平台 <a href="https://github.com/herdr-dev/herdr">herdr-core</a> 移动端与桌面端客户端</strong>
</p>

<p align="center">
  <a href="https://github.com/FaintGhost/herdr-nsgo/actions/workflows/release.yml"><img src="https://github.com/FaintGhost/herdr-nsgo/actions/workflows/release.yml/badge.svg" alt="Build & Release" /></a>
  <a href="https://github.com/FaintGhost/herdr-nsgo/releases/latest"><img src="https://img.shields.io/github/v/release/FaintGhost/herdr-nsgo?label=Release&color=10b981" alt="Latest Release" /></a>
  <img src="https://img.shields.io/badge/Go-Pure%20Go%20%2B%20NSGo%20v0.6-00ADD8" alt="Pure Go + NSGo" />
  <img src="https://img.shields.io/badge/Platforms-Android%20%7C%20iOS%20%7C%20macOS%20%7C%20Linux%20%7C%20Windows-18181b" alt="Platforms" />
</p>

---

**herdr-nsgo** 是面向 AI Coding Agent 与远程开发机打造的轻量原生客户端。围绕 [`herdr-core`](https://github.com/herdr-dev/herdr) 协议，以 **Quiet Studio** 设计语言与 **Chat / VT 双模视图**为核心，让你在手机或平板上就能丝滑查看多台开发机上的 **Claude Code、Codex、Gemini (Antigravity)、Pi / OMP** 会话、审批权限、实时切换模型与思考强度，并在需要时一键无缝切入真实 VT100 终端。

## 核心特性

### 1. Chat + VT 双模会话体验
- **结构化对话流（Chat View）**：自动解析 Claude Code、Codex、Antigravity (Gemini)、Pi / OMP 的本地 JSONL 对话记录，支持 Markdown 渲染、Chroma 全语种语法高亮、可折叠思考过程、结构化工具卡片（含 Git Diff 视图）、上下文窗口占用率指示，以及用户/助手消息的长按选词复制与一键复制。
- **实时模型 & 思考强度切换**：所有主流 Agent Harness 统一展示当前模型与思考强度芯片，零等待弹出选择器并直接通过远端指令同步切换，支持 `/slash` 远端命令与 Skill 自动补全。
- **忙碌时排队与插队**：在设置中选择忙时发送策略。消息写入终端后先显示待确认，匹配到新的用户会话记录后才确认送达。Pi 显示唯一一条完整的排队消息且输入框为空时，可以点「插队」。其他情况可点「查看终端」核对，避免中断正在执行的任务。
- **真实 VT 终端 & 无扰观察模式**：桌面/iOS 端使用 Ghostty VT，Android 端无缝运行纯 Go `VTScreen` + `core.Canvas`（完整支持 ANSI 16/256/Truecolor、OSC 7501 进度条、双指缩放、滚回与键帽栏）。默认 `observe: true` 查看不改动桌面端 PTY 列宽。
- **极速加载与热缓存**：支持冷启动 0ms 首页快照恢复、6 会话内存 LRU 热切换、父/子会话后台预取，以及 Claude `/clear` 后的活跃会话自愈追踪。

### 2. 多实例并发池 & 语义待办中心
- **与电脑端 Herdr 共用会话**。从手机新建的会话会在目标机器的 Herdr 工作区中单独打开标签页。同一目录有唯一匹配的工作区标签时会复用它。已有会话若在电脑上找不到，打开会话右上角「…」→「在电脑端 Herdr 中显示」，即可加入原会话，无需重启程序。后台任务不会自动加入。
- **并发连接池 (`CorePool`)**：同时直连多台独立 `herdr-core` 实例，采用 9 字节小端 `framed` 二进制多路复用与 `events.subscribe` 实时推送；按 `CoreID` / `MachineID` 跨核去重并优先直连，断线自动回退联邦中继。
- **语义待办 & 汇报完成**：聚合跨实例的「等你审批」「出错」「任务汇报完成」三类高优事件；支持对 Claude / Codex / Antigravity / Pi / OMP 在聊天模式和待办列表一键「允许 / 拒绝」（执行前二次校验状态防误触），并配合 Android `POST_NOTIFICATIONS` 本地系统通知提醒。
- **多模态输入**：支持一键语音听写、相册多选、拍照和剪贴板追加图片。可单独移除附件，多张图与说明一次发送。图片和文档支持分块上传（`terminal.put_begin/chunk/finish`）、项目文件与 Git Diff 浏览器。

### 3. Quiet Studio 主题工坊 & 多字体系统
- **4 套主题 × 亮暗模式**：`Quiet Studio`、`Warm Paper`、`Nordic Slate`、`Emerald Lab`（全部 8 组色板通过 WCAG AA `>= 4.5:1` 自动化对比度校验），外加 4 套终端配色方案（`Graphite`、`Tokyo Night`、`Catppuccin`、`Gruvbox`）。
- **多字体与字号调节**：内置 `JetBrains Mono Nerd`、`Fira Code`、`IBM Plex Mono` 等宽字体与正文无衬线/衬线切换，即时预览并实时生效于对话、代码与终端。
- **自适应跨端布局**：`< 680px` 手机端采用悬浮毛玻璃三 Tab 导航，`>= 680px` 平板/桌面端自动展开三栏工作台；统一顶层悬浮毛玻璃自动消失提示胶囊，零布局抖动。

### 4. 安全基线 & 应用内自动更新
- **1 分钟免密上手**：应用内自动生成 `ed25519` 密钥对并提供一键复制 `authorized_keys` 命令；凭据存于系统安全存储（Android Keystore / iOS Keychain）；强制 TOFU 主机指纹校验。
- **签名 OTA 自动更新**：接入 NSGo 原生 Ed25519 签名更新机制 + GitHub Actions 自动构建发布。Android 端打开 **设置 → 应用更新与关于 → 检查更新** 即可自动校验签名、下载并原地覆盖安装最新版本，完整保留所有主机与密钥配置。

## 安装与更新

### Android（推荐直接下载 Release）
1. 前往 [Releases 页面](https://github.com/FaintGhost/herdr-nsgo/releases/latest) 下载最新的 `herdr-nsgo-*-android-arm64.apk` 安装。
2. 后续所有更新均可在 App 内 **设置 → 检查更新** 一键完成原地升级，无需重新连线或卸载。

### 从源码开发与构建

使用 Go 1.27.5 和 NSGo v0.6.0，版本以 `go.mod` 为准。

```sh
# 1. 运行全量测试套件（含 -race 竞态检测、WCAG 对比度校验、协议与 headless UI 测试）
go test -race ./...

# 2. 本地桌面端热重载预览
go tool nsgo dev

# 3. 构建 Android ARM64 APK（纯 Go 打包，无需安装 Android SDK / Gradle）
go tool nsgo build -target android_arm64 -output dist

# 4. 通过 ADB 安装到 Android 设备
adb install -r dist/releases/herdr-nsgo-1.0.0-android-arm64.apk

# 5. 构建桌面端 / iOS
go tool nsgo build -target macos_arm64 -output dist
go tool nsgo build -target ios_arm64 -output dist
```

### 消息投递回归

PR 会运行模块校验、`go vet` 和全量竞态测试。改动发送、队列、附件、模型选择、审批、连接或对话解析时，在本机额外运行以下命令。

```sh
./scripts/check-delivery.sh
```

需要本地 hc 服务、Pi、Codex、Claude Code、Python 3 和 Go。已测试 hc 0.1.23、Pi 1.10.0、Codex 0.177.4、Claude Code 2.1.346。脚本使用独立临时终端、临时配置和回环地址上的模拟模型。缺少依赖或跳过关键用例时，脚本返回失败。真实编辑器用例由开发者在本机运行，GitHub 托管的 PR 检查不启动本机 Agent。

| 路径 | 如何判断通过 |
|---|---|
| 普通发送 | Claude Code 的模型请求中只出现一次目标消息，终端出现对应回复 |
| 排队和插队 | Pi 保持当前任务，排队、直接插队、排队后插队分别在下一次模型请求和 JSONL 中出现一次 |
| 消息顺序 | Pi 把相邻输入合成一条记录时清除对应的待确认气泡，其他待确认消息保留在发送位置 |
| 附件与模型 | Codex 的下一次请求包含选定模型、思考强度和一条说明，分别验证单图与两张图片的颜色和顺序。Claude Code 验证两张图片和一条说明，文件接收端逐字节核对两张同名图片 |
| 审批 | 仅在临时测试目录内验证 Codex 允许后生成指定内容、拒绝后文件不存在。弹窗目标改变时不得发送按键 |
| 断线重连 | Pi 排队后断开客户端，重连核对会话记录。另用模拟断流验证连接池恢复后移除待确认气泡，保留后续回复 |

复现问题时记录客户端、hc 和 Agent 版本、忙闲状态及操作顺序。逐项核对手机气泡、终端草稿或队列、会话记录与下一轮请求。**写入成功只能说明输入已经发出**。没有回显时先检查终端，避免重复提交。

## 自动构建与发布（CI / CD）

仓库内置 [`.github/workflows/release.yml`](.github/workflows/release.yml)：
- 推送 `main` 分支或 `v*` 标签后自动执行 `go test -race ./...`。
- 测试通过后自动编译 Android ARM64 APK、生成 Ed25519 签名的 `appcast-android_arm64.xml` 与 SHA-256 校验文件，并发布至 GitHub Releases。
- 需在仓库 Secrets 配置：
  - `NSGO_UPDATES_KEY`：由 `go tool nsgo keygen` 生成的更新签名私钥（对应 `nsgo.yaml` 中的 `updates.key` 公钥）。
  - `ANDROID_DEBUG_PEM_B64`：Android APK 签名密钥（Base64），确保云端产物与手机已装包签名一致，实现无感原地升级。

## 项目结构

| 模块 | 文件 | 职责 |
|---|---|---|
| **协议与连接** | [`proto.go`](proto.go) / [`framed.go`](framed.go) / [`client.go`](client.go) / [`transport.go`](transport.go) | `herdr-core` RPC 类型、9 字节 LE `framed` 多路复用、分块文件上传与 SSH 拨号 |
| **安全与配对** | [`secrets.go`](secrets.go) / [`pairing.go`](pairing.go) | 系统密钥库存储、TOFU 主机指纹固定、`ed25519` 密钥生成 |
| **多实例与状态** | [`pool.go`](pool.go) / [`app.go`](app.go) / [`snapshot_store.go`](snapshot_store.go) / [`approvals.go`](approvals.go) | `CorePool` 并发管理、跨核去重、通知权限与提醒、安全审批白名单与本地快照 |
| **对话与智能体** | [`chat_parser.go`](chat_parser.go) / [`chat_session.go`](chat_session.go) / [`chat_delivery.go`](chat_delivery.go) / [`agent_catalog.go`](agent_catalog.go) / [`syntax_highlight.go`](syntax_highlight.go) | Claude / Codex / Gemini / Pi JSONL 解析、热预取与尾部追踪、队列/插队、模型与思考强度同步、语法高亮 |
| **真实 VT 终端** | [`vt_screen.go`](vt_screen.go) / [`vt_view.go`](vt_view.go) / [`multiplexer.go`](multiplexer.go) | 纯 Go VT100/Truecolor + OSC 7501 仿真器、Ghostty/Canvas 双后端与终端多路复用器 |
| **设计系统与界面** | [`theme.go`](theme.go) / [`fonts.go`](fonts.go) / [`icons.go`](icons.go) / [`components.go`](components.go) / `screen_*.go` / [`main.go`](main.go) | Quiet Studio 多主题与多字体系统、品牌图标、悬浮提示胶囊、全量业务屏幕与自适应壳层 |
| **自动化测试** | `*_test.go` | 竞态安全测试、WCAG 对比度与无裸色检查、解析器/连接池/OTA 更新与 `nsgotest` UI 测试 |

更多界面规范见 [`DESIGN.md`](DESIGN.md)。
