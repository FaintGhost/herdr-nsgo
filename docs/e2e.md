# 端到端测试

这套测试回答一个问题：**在手机上点一下，真的 Agent 那边发生了该发生的事吗？**

每个用例都从 App 自己的界面操作（按按钮、打字），对面是一条完整的真链路：

```
App 界面（nsgotest，无屏）
  └─ 真的 hc core（独立的 HOME，不碰你自己的）
       └─ 真的 Claude Code / Codex（在 hc 的终端里跑）
            └─ 本机回环地址上的假模型（按剧本回话，不联网、不花钱、不需要账号）
```

只有模型是假的。Agent 画出来的对话框、报给 hc 的状态、写到磁盘上的对话记录、时序，全是真的。所以 Agent 升级后改了界面或者改了先后顺序，这里会直接红，而不是等到手机上才发现。

用例通过的标准一律看**对面的结果**：模型收到的请求里消息只出现一次、文件确实建出来了（或者拒绝后确实没建）、Agent 回到空闲、聊天里出现了回答。不看“按钮按下去没报错”。

## 怎么跑

```sh
scripts/e2e.sh                # 必须通过的全部场景
scripts/e2e.sh known          # 只跑“已知问题”场景，报告哪些还在
scripts/e2e.sh -run 'TestE2ECodex'   # 其余参数原样交给 go test
```

需要 `go`、`hc`、`claude`、`codex` 在 PATH 上，脚本不安装任何东西。已验证的版本记在 [`scripts/e2e-versions.env`](../scripts/e2e-versions.env)。整轮约 4 分钟。

脚本把整轮测试放在自己的目录 `~/.herdr-e2e` 里（可用 `HERDR_TEST_E2E_HOME` 改，路径要短，不能放在 `/tmp` 下）：那里有它自己的 hc core、Claude Code 和 Codex 的配置与对话记录，Agent 的设置和会话都读写这个目录，不碰你自己的。

关于你自己的 hc core：测试用的 core 有自己的 HOME、配置目录和 socket。这在两种环境里实际跑过：没有 systemd 的容器，以及 GitHub 的 Ubuntu（那里 hc 通过 systemd 启动 core）。**macOS 上没有跑过**，那里 hc 通过 launchd 启动 core；第一次在自己的 Mac 上跑之前，先用 `hc ls` 记下自己的会话，跑完再看一眼。

| 环境变量 | 作用 |
|---|---|
| `HERDR_TEST_E2E=1` | 打开这套测试。不设时全部跳过，所以平时的 `go test ./...` 不受影响 |
| `HERDR_TEST_E2E_STRICT=1` | 缺 `hc`、`claude` 或 `codex` 时算失败而不是跳过。脚本和 CI 都开着 |
| `HERDR_TEST_E2E_KNOWN=1` / `only` | 连“已知问题”场景一起跑 / 只跑它们 |
| `HERDR_TEST_E2E_HOME` | 测试用的 HOME |
| `HERDR_TEST_E2E_ARTIFACTS` | 失败现场写到哪里，默认 `.nsgo/e2e/<用例名>/` |

### 失败了看什么

每个失败的用例会留下现场：

- `failed-<终端>.screen.txt`：失败那一刻 Agent 终端上的画面，连同 hc 报的状态和标题
- `failed-app-views.txt`：App 当时的界面树
- `failed-claude-requests.json`、`failed-codex-requests.json`：假模型收到的每一个请求
- 日志里的 `notices the app showed`：App 弹过的每条提示和时间（失败时它们早就消失了）

另外，对话框类的用例每次都会把 Agent 当前版本画的对话框存一份（如 `claude-2.1.352-permission-bash.screen.txt`）。Agent 改了对话框长相时，拿新旧两份一比就知道改了什么。

## CI

[`.github/workflows/e2e.yml`](../.github/workflows/e2e.yml)：

| 什么时候 | 跑什么 | 红了说明 |
|---|---|---|
| 每个 PR、`main` 每次合并、发版前（`release.yml` 会等它通过） | 固定版本的 Claude Code 和 Codex | 这次改动弄坏了某条真实链路 |
| 同上 | “已知问题”报告（不会红） | 只是列出哪些已知问题还在、哪些已经好了 |
| 每天 05:17（上海） | 固定版本 | 对照组：它也红，说明是环境问题，不是 Agent 新版的问题 |
| 同上 | npm 上**最新**的 Claude Code 和 Codex | Agent 新版和 App 不兼容了，手机上还没人遇到 |
| 同上 | **预览版**（Claude Code `next`、Codex `alpha`），失败只提示、不算红 | 下一版要不兼容，提前几天知道 |

也可以在 Actions 页面手动运行，填任意版本号或 npm 标签。

每天那一轮红了怎么办：

1. 打开那次运行，摘要里有当时装到的版本号，失败现场在 `e2e-evidence-*` 附件里。
2. 看 `*.screen.txt`：Agent 的画面和上一次通过的那轮附件里的同名文件差在哪。
3. 修 App（多半是识别对话框或对话记录的地方），本机用 `scripts/e2e.sh` 对着新版本跑通。
4. 把 `scripts/e2e-versions.env` 里的版本号提到新版本，和修复放在同一个 PR 里。

## 覆盖了什么

### Claude Code（21 个场景）

| 功能 | 场景 | 用例 |
|---|---|---|
| 聊天 | 发一条消息，模型只收到一次，回答出现在聊天里 | `TestE2EClaudeChat` |
| 权限卡 | 允许这一次：命令真的跑了 | `TestE2EClaudePermissionAllow` |
| | 拒绝：文件没建，聊天能继续 | `TestE2EClaudePermissionDeny` |
| | 在首页和待办页直接允许，不进会话 | `TestE2EClaudePermissionFromHome` |
| | 连续两个权限请求，卡片换成第二个 | `TestE2EClaudePermissionsInARow` |
| | 卡片一出现就按允许 | `TestE2EClaudePermissionAllowAtOnce`（已知问题） |
| 提问卡 | 单选 | `TestE2EClaudeQuestionSingle` |
| | 多选后提交 | `TestE2EClaudeQuestionMulti` |
| | 一次问几个问题，逐个回答再在确认页提交 | `TestE2EClaudeQuestionSeveral` |
| | 在卡片里自己打字回答 | `TestE2EClaudeQuestionTyped` |
| | App 启动前问题已经在屏幕上 | `TestE2EClaudeQuestionAlreadyAsked` |
| | 提问和别的工具同时发出，窄终端（手机宽度） | `TestE2EClaudeQuestionBesideTools` |
| | 问题一出现卡片就该在 | `TestE2EClaudeQuestionCardPromptly`（已知问题） |
| 子 Agent | 打开子 Agent 的对话，看到任务和回答，能返回 | `TestE2EClaudeSubagent` |
| | 不打开子 Agent，主对话里看到它的结果和后续回答 | `TestE2EClaudeSubagentResult` |
| | 从子 Agent 返回后主对话继续更新 | `TestE2EClaudeBackFromSubagent`（已知问题） |
| 打断 | 停止按钮打断当前回合，接着能发下一条 | `TestE2EClaudeInterrupt` |
| 忙时发送 | Agent 还在干活时发的消息排队，之后送达一次 | `TestE2EClaudeSendWhileWorking` |
| | 新会话第一个任务还没做完时发消息 | `TestE2EClaudeSendDuringFirstTurn`（已知问题） |
| 新建会话 | 从 App 的新建面板用模板建会话，带目录和第一个任务 | `TestE2EClaudeNewSession` |
| 终端页 | 在终端页的输入栏发一行 | `TestE2EClaudeSendFromTerminal` |

### Codex（11 个场景）

| 功能 | 场景 | 用例 |
|---|---|---|
| 聊天 | 发一条消息，模型只收到一次，回答出现在聊天里 | `TestE2ECodexChat` |
| 审批卡 | 允许：命令真的跑了 | `TestE2ECodexApproveAllow` |
| | 拒绝：文件没建，聊天能继续 | `TestE2ECodexApproveDeny` |
| | 在首页展开卡片后直接允许 | `TestE2ECodexApproveFromHome` |
| 忙时发送 | 排队后送达一次 | `TestE2ECodexSendWhileWorking` |
| 打断 | 停止按钮 | `TestE2ECodexInterrupt` |
| 同目录多会话 | 两个 Codex 在同一个目录，各自的聊天显示各自的对话 | `TestE2ECodexTwoInOneFolder` |
| | 恢复的旧线程旁边有一个正在忙的 Codex | `TestE2ECodexResumedBesideAnother` |
| | 两个会话分不出来时出现选择卡，选了之后显示选中的那个 | `TestE2ECodexPickSession` |
| 新建会话 | 用 Codex 模板从 App 新建，带第一个任务 | `TestE2ECodexNewSession` |
| 终端页 | 在终端页的输入栏发一行 | `TestE2ECodexSendFromTerminal`（已知问题） |

### 不依赖 Agent

| 功能 | 用例 |
|---|---|
| 终端改了标题，App 跟着变 | `TestE2ETitleFollowsTerminal`（已知问题） |
| 首页、开会话、终端打字、新建 shell、终端结束 | `TestE2ERealCore`（原有） |
| 聊天页和会话切换 | `TestE2ERealCoreChatAndSwitcher`（原有） |
| core 重启后重连 | `TestE2ERealCoreLifecycle`（原有） |

## 已知问题

写这套测试时，它在当前代码上抓到了下面这些问题。每个都留了一个会失败的用例，用 `knownIssue(...)` 标着：平时跳过，不挡合并；`scripts/e2e.sh known` 和 CI 的 known issues 一栏会报告它们还在不在。

修好一个，就删掉对应用例里那一行 `knownIssue(...)`，它从此变成必须通过的回归用例。已经好了却没删的，报告里会写 `KNOWN ISSUE NO LONGER SHOWS`。

| 问题 | 用例 |
|---|---|
| 权限卡出现后半秒内按“允许”，按键落进 Claude Code 的输入框，权限还挂着 | `TestE2EClaudePermissionAllowAtOnce` |
| Claude Code 提问后的头 3 到 4 秒，聊天里先显示“未能自动解析”的兜底卡 | `TestE2EClaudeQuestionCardPromptly` |
| 打开过子 Agent 的对话后，主对话不再跟着 Claude Code 更新 | `TestE2EClaudeBackFromSubagent` |
| 新会话第一个任务没做完时发的消息送不到，5 秒后提示 core 不可用 | `TestE2EClaudeSendDuringFirstTurn` |
| App 丢掉了 hc 的标题事件（hc 0.1.23 发的是 `{"title": "…"}`，App 按纯字符串读），标题要等别的事件触发重读才更新。后果之一：Codex 改线程名的时机不巧时，App 拿着旧标题认不出对话，聊天里什么都不显示 | `TestE2ETitleFollowsTerminal` |
| 终端页输入栏发给 Codex 的一行只打进了输入框，没有提交 | `TestE2ECodexSendFromTerminal` |

## 还没覆盖的

这套测试现在不碰下面这些，它们仍然靠原有的单元测试、无屏界面测试，或者没有测试：

- **Pi、Gemini、Antigravity**：框架是通用的，但还没有它们的假模型和场景。Pi 的投递另有 [`scripts/check-delivery.sh`](../scripts/check-delivery.sh) 在开发机上跑。
- **图片附件、模型和思考强度选择**：同样在 `check-delivery.sh` 里有真 Agent 的用例，但不经过界面。
- **远程主机**：这里只用本机 core。SSH、多路由、中继、弱网、断线重连只有模拟连接的测试（`TestE2ERealCoreLifecycle` 覆盖了一次本机 core 重启）。
- **tmux / zellij、桌面版会话、浏览器预览、项目文件浏览、主机表单、设置页**：没有真链路的场景。
- **只有真机才有的东西**，见下一节。

## 自动测不到的，发版前在手机上过一遍

无屏测试没有真的触摸、软键盘、系统通知和安卓生命周期。下面这些只能在真机上看，大约 5 分钟：

1. 装上新包，原地升级成功，原有主机和会话还在。
2. 打开一个 Claude Code 会话，让它问一个问题：卡片出现，点选项有反应，软键盘弹出时输入栏和卡片不被挡住。
3. 让它请求一次权限：通知弹出，点通知进到对应会话，“允许这一次”生效。
4. 聊天长一点时：新消息到达自动滚到底，手动上翻后不被拽回去；子 Agent 页同样。
5. 切到后台一分钟再回来：会话还连着，离开期间的消息补上了。
6. 横竖屏各看一眼，刘海和手势条不压内容。
7. 语音输入、从相册发一张图片各试一次。

发布说明里写清楚这七项哪些实际做了。

## 加一个场景

场景就是一个普通的 Go 测试，写在 `e2e_claude_test.go` 或 `e2e_codex_test.go` 里：

```go
func TestE2EClaudeSomething(t *testing.T) {
	rig := e2eStart(t, "claude")           // 没开 HERDR_TEST_E2E 时在这里跳过
	e := rig.begin(t, 2*time.Minute)       // 这个用例自己的连接；失败时自动存现场
	// 剧本：用户消息里带 E2E:XXX-1 时，假模型这样回。
	rig.claude.Script("E2E:XXX-1", bash("touch made.txt", "建文件"), say("好了"))
	dir := e.workdir("something")
	addr := e.claude(dir, 100, 40)         // 在 hc 里起一个真的 Claude Code
	e.startApp()
	e.openSession(addr)
	e.send("建文件 E2E:XXX-1")              // 在 App 的输入栏打字并发送
	e.choose(addr, tr().AgentPromptAllowOnce())
	e.must(15*time.Second, "the command ran", func() bool { return e.fileExists(dir, "made.txt") })
}
```

几条规矩：

- 判断通过看对面的结果（文件、模型收到的请求、Agent 的状态），再加上界面上该出现的东西。
- 等待用 `e.must(时限, 说明, 条件)`，不要 `time.Sleep`。
- 每个用例用自己的目录和自己的标记（`E2E:XXX-1`），互不影响。
- 发现 App 的问题但这次不修：在用例第一行写 `knownIssue(t, "一句话说清现象")`。
