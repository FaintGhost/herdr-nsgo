package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"strconv"
	"strings"

	"github.com/herdr/herdr-nsgo/hc"
)

// A Claude chat's first open used to cost four round trips one after another: the remote $HOME,
// the session's pid file, the transcript's line count, and its last lines. On a slow link each one
// is a visible wait. claudeOpenScript does all four on the far side in one machine.exec, and the
// resolver hands the last lines to the chat with the path, so the chat shows them without asking
// again. HC_WANT is how many last lines to send; with 0 it sends only the path and the count, for a
// chat that already shows its lines. When it finds no pid file, or cannot run, the resolver goes on
// the usual way.
const claudeOpenScript = `python3 - <<'PY'
import json, os, re, sys
home = os.path.expanduser("~")
out = sys.stdout.buffer
out.write(("H\t" + home + "\n").encode())
want = int(os.environ.get("HC_WANT") or 0)
cap = int(os.environ.get("HC_CAP") or 4194304)
for pid in (os.environ.get("HC_PIDS") or "").split():
    try:
        with open(os.path.join(home, ".claude", "sessions", pid + ".json"), "rb") as f:
            m = json.load(f)
        sid = m.get("sessionId") or ""
        cwd = (m.get("cwd") or "").strip() or (os.environ.get("HC_CWD") or "").strip()
    except Exception:
        continue
    if not sid:
        continue
    path = home + "/.claude/projects/" + re.sub(r"[^A-Za-z0-9]", "-", cwd) + "/" + sid + ".jsonl"
    try:
        f = open(path, "rb")
    except Exception:
        continue
    with f:
        n, last = 0, b""
        while True:
            b = f.read(1 << 20)
            if not b:
                break
            n += b.count(b"\n")
            last = b[-1:]
        size = f.tell()
        total = n + (1 if last and last != b"\n" else 0)
        first = max(1, total - want + 1)
        need = total - first + 1 + (1 if last == b"\n" else 0)
        if want <= 0:
            out.write(("P\t%s\t%d\t1\t-1\n" % (path, total)).encode())
            break
        start, pos, seen = 0, size, 0
        while total > 0 and pos > 0 and start == 0:
            step = min(65536, pos)
            pos -= step
            f.seek(pos)
            chunk = f.read(step)
            i = len(chunk)
            while True:
                j = chunk.rfind(b"\n", 0, i)
                if j < 0:
                    break
                seen += 1
                if seen == need:
                    start = pos + j + 1
                    break
                i = j
        data = b""
        if total > 0 and size - start <= cap:
            f.seek(start)
            data = f.read(size - start)
        elif total > 0:
            data = None
        head = "P\t%s\t%d\t%d\t%d\n" % (path, total, first, -1 if data is None else len(data))
        out.write(head.encode())
        out.write(data or b"")
    break
PY`

// claudeOpenResult is what claudeOpenScript found.
type claudeOpenResult struct {
	home string
	path string
	// total is the transcript's line count; tail, when not nil, is its last lines from first.
	total int
	tail  *hc.FileReadResult
}

// parseClaudeOpen reads claudeOpenScript's output. ok is false when it is not that output.
func parseClaudeOpen(out []byte) (res claudeOpenResult, ok bool) {
	head, rest, found := bytes.Cut(out, []byte("\n"))
	if !found || !bytes.HasPrefix(head, []byte("H\t")) {
		return res, false
	}
	res.home = strings.TrimRight(string(head[2:]), "/")
	if len(rest) == 0 {
		return res, true
	}
	line, body, found := bytes.Cut(rest, []byte("\n"))
	if !found || !bytes.HasPrefix(line, []byte("P\t")) {
		return res, false
	}
	f := strings.Split(string(line[2:]), "\t")
	if len(f) != 4 {
		return res, false
	}
	total, err1 := strconv.Atoi(f[1])
	first, err2 := strconv.Atoi(f[2])
	n, err3 := strconv.Atoi(f[3])
	if err1 != nil || err2 != nil || err3 != nil || f[0] == "" || total < 0 {
		return res, false
	}
	res.path, res.total = f[0], total
	if total > 0 && n >= 0 {
		if n != len(body) || first < 1 || first > total {
			return res, false
		}
		res.tail = &hc.FileReadResult{Text: string(body), First: first, Last: total, Lines: total}
	}
	return res, true
}

// claudeFastOpen runs claudeOpenScript for the pane's process ids. ran is false when it could not
// run or said something else, and the resolver then goes on as before.
func (r *TranscriptResolver) claudeFastOpen(ctx context.Context, backend TranscriptBackend, instanceID, on string, pids []uint32, term hc.Terminal, withTail bool) (res claudeOpenResult, ran bool) {
	ids := make([]string, 0, len(pids))
	for _, p := range pids {
		if p > 0 {
			ids = append(ids, strconv.FormatUint(uint64(p), 10))
		}
	}
	if len(ids) == 0 {
		return res, false
	}
	want := 0
	if withTail {
		want = initialTailWindowLines(FormatClaude, on)
	}
	er, err := backend.MachineExec(ctx, instanceID, hc.ExecParams{
		On:      on,
		Timeout: 5.0,
		Env: map[string]string{
			"HC_PIDS": strings.Join(ids, " "),
			"HC_WANT": strconv.Itoa(want),
			"HC_CWD":  term.CurrentDir(),
		},
		Line: claudeOpenScript,
	})
	if err != nil || er.TimedOut || er.Truncated || er.Code == nil || *er.Code != 0 {
		return res, false
	}
	out, err := base64.StdEncoding.DecodeString(er.Stdout)
	if err != nil {
		return res, false
	}
	return parseClaudeOpen(out)
}

// tailFor is tail when it is the window a first open of total lines reads, else nil.
func tailFor(tail *hc.FileReadResult, total, want int) *hc.FileReadResult {
	if tail == nil || total <= 0 || tail.Last != total || tail.First != max(1, total-want+1) {
		return nil
	}
	return tail
}
