# 开发与发布

## 从源码构建

使用 Go 1.27.5 和 NSGo v0.6.0，版本以 [`go.mod`](../go.mod) 为准。

```sh
# 全量测试（含 -race、WCAG 对比度校验、协议与 headless UI 测试）
go test -race ./...

# 桌面端热重载预览
go tool nsgo dev

# Android ARM64 APK（纯 Go 打包，不需要 Android SDK 或 Gradle）
go tool nsgo build -target android_arm64 -output dist
adb install -r dist/releases/herdr-nsgo-*-android-arm64.apk

# macOS 与 iOS
go tool nsgo build -target macos_arm64 -output dist
go tool nsgo build -target ios -output dist

# Linux 与 Windows
go tool nsgo build -target linux_x64 -output dist
go tool nsgo build -target windows_x64 -output dist
```

目前只有 Android ARM64 的安装包会自动发布，其他平台需要按上面的命令自己构建。

## 消息投递回归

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

## 端到端测试

`scripts/e2e.sh` 从 App 自己的界面操作真的 hc、真的 Claude Code 和 Codex（模型是本机假模型），PR 和每天定时都会在 CI 里跑，每天那一轮用 Agent 的最新版，用来提前发现不兼容。覆盖范围、已知问题、怎么加场景、发版前要在手机上过的清单见 [`docs/e2e.md`](e2e.md)。

改动权限卡、提问卡、聊天、子 Agent、Codex 会话识别、发送或新建会话时，先在本机跑一遍：

```sh
./scripts/e2e.sh
```

## 自动构建与发布（CI / CD）

仓库内置 [`.github/workflows/release.yml`](../.github/workflows/release.yml)：
- 发版要主动触发：推送 `v*` 标签（如 `v1.0.34`），或者在 GitHub 的 Actions 页面手动运行这个流程（版本号留空则自动取下一个 `1.0.N`）。合并到 `main` 不再发版，几次合并可以攒成一个版本；`main` 每次合并后由 [`checks.yml`](../.github/workflows/checks.yml) 跑测试。
- 触发后先执行 `go test -race ./...` 和端到端测试（[`e2e.yml`](../.github/workflows/e2e.yml)，固定版本的 Claude Code 和 Codex），两者都通过后自动编译 Android ARM64 APK、生成 Ed25519 签名的 `appcast-android_arm64.xml` 与 SHA-256 校验文件，并发布至 GitHub Releases。
- 需在仓库 Secrets 配置：
  - `NSGO_UPDATES_KEY`：由 `go tool nsgo keygen` 生成的更新签名私钥（对应 `nsgo.yaml` 中的 `updates.key` 公钥）。
  - `ANDROID_DEBUG_PEM_B64`：Android APK 签名密钥（Base64），确保云端产物与手机已装包签名一致，实现无感原地升级。
- 缺少上面任何一个密钥，或者构建没有产出 `appcast-android_arm64.xml`，流程会直接失败、不发布：换了签名的 APK 装不上已有的 App，没有 appcast 的版本会让所有已装 App 查不到更新。
- 手动触发时填的版本号必须是 `1.2.3` 这种形式。
- 发布说明是上一个版本标签以来的提交标题；用带说明的标签（`git tag -a`）发版时，标签里写的话会放在最前面。

## 官网

官网在 [`site/`](../site/) 下，地址是 <https://faintghost.github.io/herdr-nsgo/>（中文）和 <https://faintghost.github.io/herdr-nsgo/en/>（英文）。页面由一份模板生成，构建需要 Node.js（CI 用 22）：

```sh
cd site
npm ci
npm run build   # tsc 把 src/*.ts 编译到 .out/，再由 build.mjs 生成 dist/
```

- [`src/template.html`](../site/src/template.html) 是两种语言共用的页面模板，[`src/constant.ts`](../site/src/constant.ts) 是全部文案（中文和英文的键必须一致，否则 `tsc` 报错），[`src/main.ts`](../site/src/main.ts) 是页面脚本。
- [`build.mjs`](../site/build.mjs) 把模板里的 `{{键}}` 换成对应语言的文案，生成 `dist/index.html`（中文）和 `dist/en/index.html`（英文），再从 [`src/404.html`](../site/src/404.html) 生成 `dist/404.html`，并写出 `robots.txt` 和 `sitemap.xml`。有键没填上会直接报错，没被用到的文案会给出警告。
- `dist/` 和 `.out/` 是构建产物，不进仓库。本地预览可以用任意静态服务器打开 `dist/`，例如 `python3 -m http.server -d dist`。

合并到 `main` 后由 [`.github/workflows/pages.yml`](../.github/workflows/pages.yml) 构建并发布到 GitHub Pages，PR 里只构建不发布。第一次使用前，需要在仓库的 Settings → Pages 里把 Source 设为 GitHub Actions。

页面截图来自真实界面，用 `nsgotest` 截取后转成 WebP 放在 `site/img/`。手机截图是 390×756，也就是 390×844 的手机去掉 54pt 状态栏和 34pt 底部指示条之后的应用区域，状态栏和指示条由页面自己画；宽屏截图是 1280×800。中文和英文（文件名带 `-en`）各有亮色、暗色两套。

## 项目结构

| 模块 | 文件 | 职责 |
|---|---|---|
| **协议与连接** | [`hc/`](../hc)：`proto.go` / `framed.go` / `client.go` / `transport.go` / `link_watch.go` / `pairing.go` | 独立的 `hc` 代码包，不依赖界面层：`herdr-core` RPC 类型、9 字节 LE `framed` 多路复用、分块文件上传、SSH 拨号、断线看门狗、主机指纹固定（连同密钥类型）与 `ed25519` 密钥生成。包里的报错文案通过 `hc.Words` 由 App 的语言目录提供 |
| **安全与配对** | [`secrets.go`](../secrets.go) / [`pairing_store.go`](../pairing_store.go) / [`keep_alive.go`](../keep_alive.go) | 系统密钥库存储（没有密钥库时退到本机加密文件）、主机指纹的本地保存、首次连接先确认指纹、Android 后台保持连接的开关 |
| **多实例与状态** | [`pool.go`](../pool.go) / [`app.go`](../app.go) / [`snapshot_store.go`](../snapshot_store.go) / [`approvals.go`](../approvals.go) | `CorePool` 并发管理、跨核去重、通知权限与提醒、安全审批白名单与本地快照 |
| **对话与智能体** | [`chat_parser.go`](../chat_parser.go) / [`chat_session.go`](../chat_session.go) / [`chat_delivery.go`](../chat_delivery.go) / [`agent_catalog.go`](../agent_catalog.go) / [`syntax_highlight.go`](../syntax_highlight.go) | Claude / Codex / Gemini / Pi JSONL 解析、热预取与尾部追踪、队列/插队、模型与思考强度同步、语法高亮 |
| **真实 VT 终端** | [`vt_screen.go`](../vt_screen.go) / [`vt_view.go`](../vt_view.go) / [`multiplexer.go`](../multiplexer.go) | 纯 Go VT100/Truecolor + OSC 7501 仿真器、Ghostty/Canvas 双后端与终端多路复用器 |
| **设计系统与界面** | [`theme.go`](../theme.go) / [`fonts.go`](../fonts.go) / [`icons.go`](../icons.go) / [`components.go`](../components.go) / `screen_*.go` / [`main.go`](../main.go) | Quiet Studio 多主题与多字体系统、品牌图标、悬浮提示胶囊、全量业务屏幕与自适应壳层 |
| **自动化测试** | `*_test.go`、`hc/*_test.go` | 竞态安全测试、WCAG 对比度与无裸色检查、解析器/连接池/OTA 更新与 `nsgotest` UI 测试 |

依赖有增减或换了许可证时，同步更新 [`THIRD_PARTY_NOTICES.md`](../THIRD_PARTY_NOTICES.md)；`go list -deps .` 能列出构建实际用到的模块。

