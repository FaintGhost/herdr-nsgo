package main

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// One word for each kind of helper a session can have, used the same way everywhere:
//
//   - 子 agent: a helper Claude runs inside its own session (the Agent tool). It has a chat of its
//     own but no terminal.
//   - 后台命令: a shell command Claude left running in the background (Bash with run_in_background).
//   - 监视: Claude's Monitor tool, watching a command's output and waking it on a match.
//   - 命令: a shell command that ran and finished.
//   - 子终端: a terminal of its own that the session opened through herdr (hc run). It is a session in
//     the list, with its own chat or screen, and the session talks to it with hc send / hc wait.
const (
	toolKindCommand    = "command"
	toolKindBackground = "background"
	toolKindBgRead     = "bgread"
	toolKindBgStop     = "bgstop"
	toolKindMonitor    = "monitor"
	toolKindAgent      = "agent"
	toolKindHerdr      = "herdr" // hc <sub>: talks to herdr; Sub says which
	toolKindEdit       = "edit"
	toolKindRead       = "read"
	toolKindSearch     = "search"
	toolKindWeb        = "web"
	toolKindOther      = "other"
)

// stepKindOf sorts a tool call into its kind. Calls parsed before kinds existed carry none and fall
// back to the tool's name.
func stepKindOf(tc ChatToolCall) string {
	if tc.Kind != "" {
		return tc.Kind
	}
	return stepKind(tc.Name)
}

var reHcCall = regexp.MustCompile(`(?:^|&&|\|\||;|\n)\s*(?:hc|herdr-core)\s+([a-z]+)\b`)

// herdrSub is the hc subcommand a shell command runs, or "".
func herdrSub(cmd string) string {
	if m := reHcCall.FindStringSubmatch(strings.TrimSpace(cmd)); m != nil {
		return m[1]
	}
	return ""
}

// herdrTarget is what an hc call acts on, without "hc <sub>" and the --bg flag.
func herdrTarget(cmd string) string {
	loc := reHcCall.FindStringSubmatchIndex(strings.TrimSpace(cmd))
	if loc == nil {
		return ""
	}
	rest := strings.TrimSpace(strings.TrimSpace(cmd)[loc[1]:])
	rest = strings.TrimSpace(strings.Replace(rest, "--bg", "", 1))
	return singleLineClip(strings.Join(strings.Fields(rest), " "), 64)
}

func toolArgsMap(rawArgs any) map[string]any {
	switch v := rawArgs.(type) {
	case map[string]any:
		return v
	case json.RawMessage:
		var m map[string]any
		if json.Unmarshal(v, &m) == nil {
			return m
		}
		var inner string
		if json.Unmarshal(v, &inner) == nil && json.Unmarshal([]byte(inner), &m) == nil {
			return m
		}
	case string:
		var m map[string]any
		if json.Unmarshal([]byte(v), &m) == nil {
			return m
		}
	}
	return nil
}

func argTrue(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case string:
		return strings.EqualFold(strings.TrimSpace(b), "true")
	}
	return false
}

func argString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
		if parts, ok := m[k].([]any); ok && len(parts) > 0 {
			var ss []string
			for _, p := range parts {
				if s, ok := p.(string); ok {
					ss = append(ss, s)
				}
			}
			return strings.Join(ss, " ")
		}
	}
	return ""
}

// classifyTool sorts a call by what it does, not only by its name: a Bash call may be a plain
// command, a command left in the background, or a call to herdr that opens or talks to a child
// terminal. sub is the hc subcommand of a herdr call; target, when set, replaces the call's target.
func classifyTool(name string, rawArgs any) (kind, sub, target string) {
	n := strings.ToLower(strings.TrimSpace(name))
	args := toolArgsMap(rawArgs)
	switch n {
	case "monitor":
		return toolKindMonitor, "", argString(args, "description")
	case "bashoutput", "taskoutput":
		return toolKindBgRead, "", argString(args, "task_id", "bash_id", "shell_id", "id")
	case "killshell", "killbash", "taskstop":
		return toolKindBgStop, "", argString(args, "task_id", "shell_id", "bash_id", "id")
	}
	kind = stepKind(name)
	switch kind {
	case toolKindCommand:
		cmd := argString(args, "command", "cmd", "CommandLine")
		if s := herdrSub(cmd); s != "" {
			return toolKindHerdr, s, herdrTarget(cmd)
		}
		if argTrue(args["run_in_background"]) {
			return toolKindBackground, "", ""
		}
	case toolKindAgent:
		return kind, "", argString(args, "description")
	}
	return kind, "", ""
}

// toolKindLabel is the word a tool row shows for its kind; a kind with no word of its own shows the
// tool's name.
func toolKindLabel(tc ChatToolCall) string {
	switch stepKindOf(tc) {
	case toolKindCommand:
		return tr().AgentKindCommand()
	case toolKindBackground:
		return tr().AgentKindBackground()
	case toolKindBgRead:
		return tr().AgentKindBgRead()
	case toolKindBgStop:
		return tr().AgentKindBgStop()
	case toolKindMonitor:
		return tr().AgentKindMonitor()
	case toolKindAgent:
		return tr().AgentKindSubagent()
	case toolKindHerdr:
		switch tc.Sub {
		case "run":
			return tr().AgentKindTermRun()
		case "send", "keys", "put":
			return tr().AgentKindTermSend()
		case "wait":
			return tr().AgentKindTermWait()
		case "read", "get":
			return tr().AgentKindTermRead()
		case "kill", "rm", "interrupt":
			return tr().AgentKindTermStop()
		case "ls":
			return tr().AgentKindTermList()
		case "exec":
			return tr().AgentKindRemoteExec()
		case "file":
			return tr().AgentKindRemoteFile()
		}
		return "herdr"
	case toolKindEdit:
		return tr().CommonEdit()
	case toolKindRead:
		return tr().AgentKindRead()
	case toolKindSearch:
		return tr().AgentKindSearch()
	case toolKindWeb:
		return tr().AgentKindWeb()
	}
	return tc.Name
}

func toolKindIcon(tc ChatToolCall) func() *core.SVG {
	switch stepKindOf(tc) {
	case toolKindCommand:
		return lucide.Terminal
	case toolKindBackground, toolKindBgRead, toolKindBgStop:
		return lucide.Timer
	case toolKindMonitor:
		return lucide.Eye
	case toolKindAgent:
		return lucide.Bot
	case toolKindHerdr:
		return lucide.SquareTerminal
	case toolKindEdit:
		return lucide.Pencil
	case toolKindRead:
		return lucide.FileText
	case toolKindSearch:
		return lucide.Search
	case toolKindWeb:
		return lucide.Globe
	}
	return lucide.Wrench
}

var reClaudeAgentID = regexp.MustCompile(`^a[0-9a-f]{16}$`)
var reBackgroundID = regexp.MustCompile(`(?i)\bwith ID:\s*([A-Za-z0-9_-]+)`)

// recordKinds says what each background id in a transcript is: the subagent an Agent call
// started, or the command a background Bash or a Monitor call left running.
func recordKinds(items []ChatTurnItem) map[string]string {
	out := map[string]string{}
	for _, it := range items {
		for _, tc := range it.Tools {
			k := stepKindOf(tc)
			if tc.AgentID != "" {
				out[tc.AgentID] = toolKindAgent
			}
			if k == toolKindBackground || k == toolKindMonitor {
				if m := reBackgroundID.FindStringSubmatch(tc.Output); m != nil {
					out[m[1]] = k
				}
			}
		}
	}
	return out
}

// recordKindLabel names what a working record is, from the transcript, else from the shape of
// Claude Code's ids (a subagent's is "a" and 16 hex digits, a background command's starts with "b").
func recordKindLabel(id string, known map[string]string) string {
	switch known[id] {
	case toolKindAgent:
		return tr().AgentKindSubagent()
	case toolKindBackground:
		return tr().AgentKindBackground()
	case toolKindMonitor:
		return tr().AgentKindMonitor()
	}
	switch {
	case reClaudeAgentID.MatchString(id):
		return tr().AgentKindSubagent()
	case len(id) >= 6 && id[0] == 'b' && !strings.ContainsAny(id, "-_ "):
		return tr().AgentKindBackground()
	}
	return ""
}

// taskNoticeKind names what a <task-notification> is about, from its summary or its id.
func taskNoticeKind(id, summary string) string {
	s := strings.ToLower(strings.TrimSpace(summary))
	switch {
	case strings.HasPrefix(s, "agent ") || strings.HasPrefix(s, "subagent "):
		return tr().AgentKindSubagent()
	case strings.HasPrefix(s, "monitor"):
		return tr().AgentKindMonitor()
	case strings.HasPrefix(s, "background command") || strings.HasPrefix(s, "command "):
		return tr().AgentKindBackground()
	}
	return recordKindLabel(id, nil)
}

// backgroundTargets maps each background id in a transcript to what it runs: the command of a
// background Bash, the description of a Monitor, the description of an Agent.
func backgroundTargets(items []ChatTurnItem) map[string]string {
	out := map[string]string{}
	for _, it := range items {
		for _, tc := range it.Tools {
			switch stepKindOf(tc) {
			case toolKindBackground, toolKindMonitor:
				if m := reBackgroundID.FindStringSubmatch(tc.Output); m != nil && tc.Target != "" {
					out[m[1]] = tc.Target
				}
			case toolKindAgent:
				if tc.AgentID != "" && tc.Target != "" {
					out[tc.AgentID] = tc.Target
				}
			}
		}
	}
	return out
}

// toolRowTarget is what a step's row names: for reading or stopping a background command, the
// command itself rather than its id.
func toolRowTarget(tc ChatToolCall, items func() []ChatTurnItem) string {
	switch stepKindOf(tc) {
	case toolKindBgRead, toolKindBgStop:
		if t := backgroundTargets(items())[tc.Target]; t != "" {
			return t
		}
	}
	return tc.Target
}
