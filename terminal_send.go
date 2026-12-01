package main

import (
	"fmt"
	"strings"
)

// unsafeTerminalText reports whether text sent to a shell would do more than one plain line:
// several lines each run as a command, and control characters (escape sequences) act on the
// terminal itself.
func unsafeTerminalText(text string) bool {
	for _, r := range text {
		if r == '\n' || r == '\r' || r < 0x20 && r != '\t' || r == 0x7f {
			return true
		}
	}
	return false
}

// terminalSendGuard asks for a second press before sending unsafe text to a terminal, the way
// "click again to confirm" works: no dialog, nothing moves on screen.
type terminalSendGuard struct {
	armedText string
	armedAt   int64 // unix ms
}

// terminalConfirmWindowMS is how long a first press stays armed.
const terminalConfirmWindowMS = 4000

// allow reports whether text may be sent at nowMS. Unsafe text needs the same text pressed again
// within the window; the confirmation is spent once used.
func (g *terminalSendGuard) allow(text string, nowMS int64) bool {
	if !unsafeTerminalText(text) {
		return true
	}
	if g.armedText == text && nowMS-g.armedAt <= terminalConfirmWindowMS {
		g.armedText, g.armedAt = "", 0
		return true
	}
	g.armedText, g.armedAt = text, nowMS
	return false
}

// notice explains what pressing again will do.
func (g *terminalSendGuard) notice(text string) string {
	lines := strings.Count(strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), "\n") + 1
	if lines > 1 {
		return fmt.Sprintf("这段文字有 %d 行，发送后会逐行执行；再按一次发送确认", lines)
	}
	return "这段文字含控制字符，会直接作用于终端；再按一次发送确认"
}
