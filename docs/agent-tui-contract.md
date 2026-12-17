# App 依赖的 Agent 终端界面细节

herdr-nsgo 大部分信息来自两处稳定来源：herdr-core 上报的终端状态（忙、空闲、等待确认），以及各 Agent 写在磁盘上的会话记录（JSONL）。**消息是否送达只看会话记录里有没有出现对应的用户消息，不看屏幕文字。**

但有几类功能没有别的办法，只能读 Agent 终端屏幕上的文字，或者按 Agent 自己的快捷键。Agent 升级后改了文案或按键，这些功能就会失效。本文列出全部这类依赖，Agent 发新版后按这张表逐项核对。

Agent 种类由 `DetectHarnessKind`（[`chat_parser.go`](../chat_parser.go)）判断：`claude`、`codex`、`pi`、`omp`、`antigravity`（含 agy、gemini）。

## 1. 发送消息

| Agent | 场景 | 发送的按键 | 依赖的屏幕文字 | 位置 |
| --- | --- | --- | --- | --- |
| 全部 | 普通发送 | herdr-core 的 `terminal.send`（粘贴后回车） | 无 | `chat_delivery.go` |
| Claude | 插队 | 粘贴后 `Ctrl+X Ctrl+S`（Claude 的 `chat:sendNow`） | 无 | `alternateSubmitKey` |
| Codex | 排队 | 粘贴后 `Tab` | 无 | `alternateSubmitKey` |
| Pi | 插队 / 排队 | 粘贴后 `Enter` / `Alt+Enter` | 输入框是最后两条以 `──` 开头并结尾的横线之间的区域，且必须为空；下方出现 `[y/n]` 时不发送 | `piEditor` |
| Pi | 把排队的消息改为插队 | `Alt+Up`，确认后 `Enter` | `↳ Option+Up to edit all queued messages`（或 `Alt+Up`）、`Follow-up: <原文>`、`Restored 1 queued message to editor` | `piOnlyFollowUp`、`steerQueuedChat` |

默认发送方式：Claude 排队，Pi 和 Codex 插队，其余普通发送（`defaultSubmitMode`）。

## 2. 图片和文件附件

| Agent | 依赖 | 位置 |
| --- | --- | --- |
| Claude、Codex | 粘贴图片路径后，屏幕上 `[Image #` 的出现次数加一才算贴上 | `nativeImageMarker`、`submitChatImages` |
| Antigravity | 屏幕出现 `media attached` 才算贴上；只支持单张 | 同上 |
| Pi、OMP、其他 | 不走原生粘贴，改为发送一行“请读取附件文件 …”的文字 | `chat_image.go` |

## 3. 权限确认和提问

**权限确认框**（`ParseInteractivePrompt`，[`prompt_inspector.go`](../prompt_inspector.go)，全部 Agent）：

- 当前行标记：`❯` `›` `→` `▸` `>`
- 选项行：`1. 文字` 或 `1) 文字`
- 跳过的底部提示：`to navigate`、`to select`、`to cancel`、`to toggle`、`to switch`、`to confirm`、`press enter`、`esc to`、`space to toggle`、`tab to switch`、`n to add a note`
- 跳过的状态栏：`bypass permissions on`、`shift+tab to cycle`、`? for shortcuts`、`ctrl+c to interrupt`，以及由 `─━═-╭╮╰╯│` 组成的边框线
- 拒绝类选项（显示为危险色）：`no`、`deny`、`cancel`、`reject`、`decline`、`拒绝`、`取消`
- 需要输入文字的选项：`tell claude what to do`、`type something`、`type your own`、`other`、`其他`
- 回答方式：按 `Down` / `Up` 移到目标行再按 `Enter`；发送前会重新读屏，选项对不上就什么都不发

**一键允许 / 拒绝**（`inlineApprovalRequest`，[`approvals.go`](../approvals.go)）：允许只认这些选项文字：`yes`、`yes, proceed (y)`、`yes, proceed`、`allow`、`allow once`、`允许`、`仅允许一次`。

**提问对话框**（[`prompt_question.go`](../prompt_question.go)，仅 Claude 和 Pi，其余 Agent 提示去终端操作）：

- 选项行 `1. 文字`，当前行 `❯`，多选框 `[ ]` / `[✔]`
- 复核页靠 `Review your answers`、`Submit answers`、`Ready to submit` 识别
- 回答方式：数字键选择，`Tab` 切到下一题，`Enter` 提交

## 4. 切换模型和思考强度

**发送的命令**（`agentSelectorCommand`、`DirectApplyCommand`）：

| Agent | 模型 | 思考强度 |
| --- | --- | --- |
| Claude、Antigravity | `/model <名称>` | `/effort <级别>` |
| Codex | `/model <名称>` | `/model --reasoning=<级别>` |
| Pi、OMP | `/model <名称>` | `/thinking <级别>` |

**读取 Agent 自己的菜单**（`parsePickerPage`，[`mobile_picker.go`](../mobile_picker.go)）：

- Claude 思考强度滑块：需要 `←/→ to adjust`、`esc to cancel`、`smarter`，`▲` 所在列对应下一行的级别名
- Pi：需要 `enter to select` 和 `to cancel`；强度菜单有 `Thinking Level`，模型菜单有 `Model Name:` 或 `select model`，模型行带 ` [provider]`
- 其余：标题含 `select reasoning effort` / `select reasoning level` / `select effort` 或 `select model` / `select a model`，且含 `esc`
- 当前行标记 `→` `❯` `›`，当前值标记 `✓`、` ✔`、` (current)`
- 屏幕上已有 `esc to cancel`、`enter to select`、`esc close`、`esc back`、`esc to go back` 时不会再打开菜单（`looksLikeOpenDialog`）

## 5. 其他

- Claude 工作中的动画行（`claude_spinner.go`）：只用来显示“正在做什么”和耗时，不用来判断忙闲
- Pi 的窗口标题前缀 `π`（`hc.CleanSessionTitle`）会被去掉
- Claude 用的 `⏵ ⏴ ⏺ ⏸` 四个符号在手机字体里缺失，显示时换成 `▸ ◂ ● ‖`（`mapTerminalGlyph`）

## 测试覆盖情况

| 依赖 | 普通测试 | 备注 |
| --- | --- | --- |
| Claude / Pi 提问对话框 | 有，用的是真实抓取的屏幕（`testdata/askq/`，Claude Code 2.1.337、Pi 1.8.0） | 覆盖最好 |
| 权限确认框（Claude、Codex、Antigravity） | 有，屏幕是手写的 | 没有 Pi、OMP 的样例 |
| 模型 / 强度菜单（Claude 滑块、Codex、Pi 强度） | 有，屏幕是手写的 | 没有 Claude 模型列表、OMP、Antigravity 菜单的样例 |
| Pi 排队和插队 | 有，屏幕是手写的 | `Restored 1 queued message to editor` 只在需手动开启的真机测试里验证 |
| Claude 插队键、Codex 排队键 | 只检查了按键常量 | 行为靠需手动开启的真机测试 |
| 图片粘贴 | Claude 有；Codex 只有真机测试；Antigravity 没有 | |
| 一键允许的选项文字、命令格式、`looksLikeOpenDialog`、标题和符号替换 | 有（`agent_tui_contract_test.go`） | |

需手动开启的真机测试用环境变量打开：`HERDR_TEST_PI_DELIVERY`、`HERDR_TEST_CLAUDE_DELIVERY`、`HERDR_TEST_CODEX_DELIVERY`、`HERDR_TEST_NATIVE_IMAGE`、`HERDR_TEST_PI_BINARY`、`HERDR_TEST_GESTURE`。

## Agent 发新版后的核对步骤

1. 在装有新版 Agent 的机器上跑一遍上面的真机测试。
2. 失败的项对照本文找到依赖的文字或按键，更新代码里的字面量。
3. 把新版屏幕抓下来放进 `testdata/`，补一个普通测试，避免下次再靠真机才能发现。
