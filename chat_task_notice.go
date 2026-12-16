package main

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Claude Code tells the model that a background task (a subagent, a background shell)
// changed by writing a <task-notification> block into the transcript as a user turn.
// Shown raw it reads as a wall of XML in the person's own bubble, so the chat reads it
// as a notice: what the task is, how it ended, and the start of what it reported.
var reTaskNotification = regexp.MustCompile(`(?s)<task-notification>(.*?)</task-notification>`)

// taskNoticeResultRunes caps how much of a task's report the bubble repeats; the agent's
// own reply after it usually sums it up, and the whole report stays in the terminal.
const taskNoticeResultRunes = 600

func taskNoticeField(block, tag string) string {
	open, close := "<"+tag+">", "</"+tag+">"
	i := strings.Index(block, open)
	if i < 0 {
		return ""
	}
	rest := block[i+len(open):]
	j := strings.Index(rest, close)
	if j < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:j])
}

func taskNoticeStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "complete", "done", "success", "succeeded":
		return tr().AgentTaskStatusDone()
	case "failed", "error", "errored":
		return tr().AgentTaskStatusFailed()
	case "killed", "stopped", "cancelled", "canceled", "aborted":
		return tr().AgentTaskStatusStopped()
	case "running", "in_progress", "pending":
		return tr().AgentTaskStatusRunning()
	case "":
		return tr().AgentTaskStatusUpdated()
	}
	return status
}

func capRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n])) + "…"
}

// readTaskNotifications turns a prompt made of <task-notification> blocks into the
// notice's body and header. ok is false when s holds no such block.
func readTaskNotifications(s string) (body, label string, ok bool) {
	blocks := reTaskNotification.FindAllStringSubmatch(s, -1)
	if len(blocks) == 0 {
		return "", "", false
	}
	parts := make([]string, 0, len(blocks)+1)
	var statuses, kinds []string
	for _, m := range blocks {
		b := m[1]
		status := taskNoticeStatus(taskNoticeField(b, "status"))
		statuses = append(statuses, status)
		kinds = append(kinds, taskNoticeKind(taskNoticeField(b, "task-id"), taskNoticeField(b, "summary")))
		head := taskNoticeField(b, "summary")
		if head == "" {
			if id := taskNoticeField(b, "task-id"); id != "" {
				head = tr().AgentTaskNamed(id)
			} else {
				head = tr().AgentBackgroundTask()
			}
		}
		part := head
		if res := taskNoticeField(b, "result"); res != "" {
			part += "\n\n" + capRunes(res, taskNoticeResultRunes)
		}
		parts = append(parts, part)
	}
	// Anything outside the blocks is Claude Code's pointer to the output file, written for
	// the model; keep only lines that are something else.
	var extra []string
	for _, line := range strings.Split(reTaskNotification.ReplaceAllString(s, ""), "\n") {
		t := strings.TrimSpace(line)
		low := strings.ToLower(t)
		if t == "" || strings.Contains(low, "output file") || strings.Contains(low, "output-file") {
			continue
		}
		extra = append(extra, t)
	}
	if len(extra) > 0 {
		parts = append(parts, strings.Join(extra, "\n"))
	}
	if len(blocks) == 1 {
		label = nonEmpty(kinds[0], tr().AgentBackgroundTask()) + " · " + statuses[0]
	} else {
		label = tr().AgentTaskUpdates(len(blocks))

	}
	return strings.Join(parts, "\n\n"), label, true
}
