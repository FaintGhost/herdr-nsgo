package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// askSim is an AskUserQuestion dialog as Claude Code 2.1.337 and Pi 1.8.0 answered real key
// presses (testdata/askq/*.keys.json, and the answers their transcripts recorded). A key no
// measurement covers is recorded as unmeasured instead of guessed, and fails the test.
type askSim struct {
	harness    string
	qs         []PendingQuestionItem
	step       int // len(qs) is the Review screen
	row        int // the ❯ row: options 1..n, "Type something" n+1, multiSelect's Submit n+2
	checked    [][]bool
	answers    [][]string
	done       bool
	unmeasured []string
}

func newAskSim(harness string, pq PendingQuestion) *askSim {
	s := &askSim{harness: harness, qs: pq.Questions, row: 1}
	for _, q := range pq.Questions {
		s.checked = append(s.checked, make([]bool, len(q.Options)))
		s.answers = append(s.answers, nil)
	}
	return s
}

func (s *askSim) review() bool { return s.step == len(s.qs) }

func (s *askSim) refuse(what string) {
	s.unmeasured = append(s.unmeasured, fmt.Sprintf("%s on %s", what, s.frame()))
}

func (s *askSim) next() {
	s.step++
	s.row = 1
}

// answered moves on from a single-select question: one question submits, several go to the next.
func (s *askSim) answered(answer string) {
	s.answers[s.step] = []string{answer}
	if len(s.qs) == 1 {
		s.done = true
		return
	}
	s.next()
}

func (s *askSim) key(k string) {
	if s.done {
		s.refuse("key " + k + " after the answer")
		return
	}
	if s.review() {
		if k == "enter" && s.row == 1 {
			s.done = true
		} else {
			s.refuse("key " + k)
		}
		return
	}
	q := s.qs[s.step]
	n := len(q.Options)
	last := n + 1
	if q.MultiSelect {
		last = n + 2
	}
	if d, err := strconv.Atoi(k); err == nil && d >= 1 && d <= n {
		if q.MultiSelect {
			s.checked[s.step][d-1] = !s.checked[s.step][d-1]
		} else {
			s.answered(q.Options[d-1].Label)
		}
		return
	}
	switch {
	case q.MultiSelect && (k == "space" || k == "enter") && s.row <= n:
		s.checked[s.step][s.row-1] = !s.checked[s.step][s.row-1]
	case q.MultiSelect && k == "enter" && s.row == n+2 && len(s.qs) == 1 && s.harness == "claude":
		s.step = len(s.qs)
		s.row = 1
	case q.MultiSelect && k == "enter" && s.row == n+2 && len(s.qs) == 1 && s.harness == "pi":
		s.done = true
	case k == "tab" && len(s.qs) > 1:
		s.next()
	case k == "tab" && s.harness == "claude":
		s.step = len(s.qs)
		s.row = 1
	case k == "tab" && s.harness == "pi":
		// A single-question Pi dialog has no tabs: Tab leaves it as it is.
	case k == "down" && s.row < last:
		s.row++
	default:
		s.refuse("key " + k)
	}
}

// paste is terminal.send with force: the text, then Enter.
func (s *askSim) paste(text string) {
	if s.done || s.review() || s.qs[s.step].MultiSelect || s.harness != "claude" || s.row != len(s.qs[s.step].Options)+1 {
		s.refuse(fmt.Sprintf("pasting %q", text))
		return
	}
	s.answered(text)
}

// recorded is each question's answer as far as the dialog has it.
func (s *askSim) recorded() [][]string {
	out := make([][]string, len(s.qs))
	for i, q := range s.qs {
		if !q.MultiSelect {
			out[i] = s.answers[i]
			continue
		}
		for j, on := range s.checked[i] {
			if on {
				out[i] = append(out[i], q.Options[j].Label)
			}
		}
	}
	return out
}

// frame names the dialog state a screen shows: "q2@1[1,3]" is question 2 with ❯ on row 1 and boxes
// 1 and 3 ticked, "review@1" the Review screen, "done" the dialog gone.
func (s *askSim) frame() string {
	if s.done {
		return "done"
	}
	if s.review() {
		return fmt.Sprintf("review@%d", s.row)
	}
	var ticks []string
	for i, on := range s.checked[s.step] {
		if on {
			ticks = append(ticks, strconv.Itoa(i+1))
		}
	}
	return fmt.Sprintf("q%d@%d[%s]", s.step+1, s.row, strings.Join(ticks, ","))
}

func (s *askSim) press(step string) {
	if text, ok := strings.CutPrefix(step, "text:"); ok {
		s.paste(text)
		return
	}
	for _, k := range strings.Split(step, ",") {
		s.key(k)
	}
}

// askCapture is one keys.py run against a real harness: the screen and status after each step.
type askCapture struct {
	Steps []struct {
		Step   string     `json:"step"`
		Status *hc.Status `json:"status"`
		Text   string     `json:"text"`
	} `json:"steps"`
}

func loadAskCapture(t *testing.T, name string) askCapture {
	t.Helper()
	var c askCapture
	if err := json.Unmarshal([]byte(askqFixture(t, name+".keys.json")), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func askqFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "askq", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func askqPendingQuestion(t *testing.T, payload string) PendingQuestion {
	t.Helper()
	pq, ok := ExtractPendingQuestionFromItems([]ChatTurnItem{{
		ID:    "tg",
		Role:  RoleToolGroup,
		Tools: []ChatToolCall{{ID: "toolu_askq", Name: "AskUserQuestion", RawInput: askqFixture(t, payload)}},
	}})
	if !ok || len(pq.Questions) == 0 {
		t.Fatalf("the transcript holds no pending question: %+v", pq)
	}
	return pq
}

// The simulator is the test's model of the real dialogs, so it must replay every captured run:
// the dialog state each screen showed, and the answers the transcript recorded.
func TestAskSimReplaysTheMeasuredDialogs(t *testing.T) {
	for _, c := range []struct {
		capture, payload, harness string
		frames                    []string // after each captured step, the first before any key
		more                      []string // keys pressed by hand on the same terminal afterwards
		submitted                 bool
		answers                   [][]string
	}{
		{"claude-p2-multi-question", "p2_two_multi.json", "claude",
			[]string{"q1@1[]", "q1@1[2]", "q1@1[1,2]", "q1@1[2]", "q2@1[]", "review@1", "done", "done"}, nil,
			true, [][]string{{"代理池"}, {"界面配置优先 (推荐)"}}},
		{"claude-p3-four-tabs-46", "p3_four_tabs.json", "claude",
			[]string{"q1@1[]", "q2@1[]", "q3@1[]", "q4@1[]", "review@1", "review@1"}, nil,
			false, [][]string{{"Stockline"}, {"石墨灰"}, {"默认展开"}, {"品牌名 · 页面名"}}},
		{"claude-p5-free-text", "p5_english.json", "claude",
			[]string{"q1@1[]", "q1@3[]", "done", "done"}, nil,
			true, [][]string{{"hello world"}}},
		{"claude-p5-digit", "p5_english.json", "claude",
			[]string{"q1@1[]", "done", "done"}, nil,
			true, [][]string{{"SQLite"}}},
		{"claude-p6-submit-row", "p6_single_multi.json", "claude",
			[]string{"q1@1[]", "q1@1[1]", "q1@1[1,3]", "q1@5[1,3]", "review@1", "review@1"}, nil,
			false, [][]string{{"插件中心", "离线缓存"}}},
		{"claude-p6-tab", "p6_single_multi.json", "claude",
			[]string{"q1@1[]", "q1@1[2]", "review@1", "review@1"}, []string{"enter"},
			true, [][]string{{"代理池"}}},
		{"claude-p7", "p7_single_then_multi.json", "claude",
			[]string{"q1@1[]", "q2@1[]", "q2@1[1]", "q2@1[1,3]", "review@1", "review@1"}, []string{"enter"},
			true, [][]string{{"Green"}, {"Small", "Large"}}},
		{"claude-p7-free-text", "p7_single_then_multi.json", "claude",
			[]string{"q1@1[]", "q1@4[]", "q2@1[]", "q2@1[1]", "review@1", "review@1"}, []string{"enter"},
			true, [][]string{{"teal please"}, {"Small"}}},
		{"pi-p2", "p2_two_multi.json", "pi",
			[]string{"q1@1[]", "q1@1[2]", "q1@1[1,2]", "q2@1[]", "review@1", "done", "done"}, nil,
			true, [][]string{{"插件中心", "代理池"}, {"界面配置优先 (推荐)"}}},
		{"pi-p5", "p5_english.json", "pi",
			[]string{"q1@1[]", "done", "done"}, nil,
			true, [][]string{{"SQLite"}}},
		{"pi-p6", "p6_single_multi.json", "pi",
			[]string{"q1@1[]", "q1@1[2]", "q1@1[2]", "q1@1[2]"}, []string{"down", "down", "down", "down", "enter"},
			true, [][]string{{"代理池"}}},
		{"pi-p7", "p7_single_then_multi.json", "pi",
			[]string{"q1@1[]", "q2@1[]", "q2@1[1]", "q2@1[1,3]", "review@1", "review@1"}, []string{"enter"},
			true, [][]string{{"Green"}, {"Small", "Large"}}},
	} {
		t.Run(c.capture, func(t *testing.T) {
			capture := loadAskCapture(t, c.capture)
			sim := newAskSim(c.harness, askqPendingQuestion(t, c.payload))
			if len(capture.Steps) != len(c.frames) {
				t.Fatalf("the capture has %d steps, the test names %d frames", len(capture.Steps), len(c.frames))
			}
			for i, st := range capture.Steps {
				if i > 0 && st.Step != "final" {
					sim.press(st.Step)
				}
				if got := sim.frame(); got != c.frames[i] {
					t.Fatalf("after step %d %q the simulator stands on %s, the screen shows %s", i, st.Step, got, c.frames[i])
				}
			}
			for _, k := range c.more {
				sim.key(k)
			}
			if sim.done != c.submitted || !slices.EqualFunc(sim.recorded(), c.answers, slices.Equal) || len(sim.unmeasured) > 0 {
				t.Fatalf("submitted=%v answers=%q unmeasured=%q, the real run: submitted=%v answers=%q", sim.done, sim.recorded(), sim.unmeasured, c.submitted, c.answers)
			}
		})
	}
}

// askFrame is a screen the terminal shows and its status at that moment.
type askFrame struct {
	text   string
	status *hc.Status
}

// askFrames maps each dialog state a capture went through to the screen the harness showed.
func askFrames(t *testing.T, harness string, pq PendingQuestion, captures ...string) map[string]askFrame {
	t.Helper()
	frames := map[string]askFrame{}
	for _, name := range captures {
		sim := newAskSim(harness, pq)
		for i, st := range loadAskCapture(t, name).Steps {
			if i > 0 && st.Step != "final" {
				sim.press(st.Step)
			}
			if _, seen := frames[sim.frame()]; !seen {
				frames[sim.frame()] = askFrame{text: st.Text, status: st.Status}
			}
		}
	}
	return frames
}

func blockedOnQuestion(app string) *hc.Status {
	return &hc.Status{State: "blocked", Kind: "question", App: app}
}

// askTerminal is one machine whose terminal t1 runs a harness's question dialog: terminal.read
// shows the screen captured for the dialog's state, and terminal.keys and terminal.send drive it.
type askTerminal struct {
	t       *testing.T
	ui      *nsgotest.App
	app     *App
	key     TermKey
	harness string

	mu       sync.Mutex
	sim      *askSim
	frames   map[string]askFrame
	shown    *askFrame // when set, the terminal shows this instead of the dialog's state
	sent     []string
	reads    int
	holdRead chan struct{}
}

func startAskTerminal(t *testing.T, harness string, pq PendingQuestion, frames map[string]askFrame) *askTerminal {
	t.Helper()
	return startAskTerminalWith(t, harness, pq, frames, func(cx *core.Scope, _ *App) core.Node { return core.View{} })
}

// startAskTerminalWith renders root over the app before t1 shows up on the machine.
func startAskTerminalWith(t *testing.T, harness string, pq PendingQuestion, frames map[string]askFrame, root func(*core.Scope, *App) core.Node) *askTerminal {
	t.Helper()
	h := &askTerminal{
		t:       t,
		key:     TermKey{InstanceID: "mac", Addr: "t1"},
		harness: harness,
		sim:     newAskSim(harness, pq),
		frames:  frames,
	}
	h.ui = nsgotest.Start(t, func(cx *core.Scope) core.Node {
		h.app = NewApp(cx)
		h.app.pool = NewCorePool(nil, nil)
		return root(cx, h.app)
	}, nsgotest.Size(390, 844))

	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() { clientConn.Close(); serverConn.Close() })
	go h.serve(serverConn)
	done := make(chan struct{})
	close(done)
	h.app.pool.workers = map[string]*coreWorker{
		"mac": {host: hc.Host{ID: "mac", Label: "mac"}, client: hc.NewClient(clientConn), cancel: func() {}, done: done},
	}
	h.app.SeedSnapshots([]InstanceSnapshot{{InstanceID: "mac", InstanceName: "mac", Online: true, Terminals: []hc.Terminal{h.term()}}})
	return h
}

func (h *askTerminal) current() askFrame {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.shown != nil {
		return *h.shown
	}
	return h.frames[h.sim.frame()]
}

// dialog reports where the dialog stands and what reached the terminal.
func (h *askTerminal) dialog() (frame string, done bool, recorded [][]string, unmeasured, sent []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sim.frame(), h.sim.done, h.sim.recorded(), slices.Clone(h.sim.unmeasured), slices.Clone(h.sent)
}

func (h *askTerminal) show(f *askFrame) {
	h.mu.Lock()
	h.shown = f
	h.mu.Unlock()
}

// term is t1 as terminal.get reports it now.
func (h *askTerminal) term() hc.Terminal {
	argv := []string{"claude"}
	if h.harness != "claude" {
		argv = []string{h.harness}
	}
	return hc.Terminal{Address: "t1", State: "live", Cwd: "/repo", Status: h.current().status, Foreground: &hc.Foreground{PID: 34488, Name: h.harness, Cwd: "/repo", Argv: argv}}
}

func (h *askTerminal) serve(conn net.Conn) {
	br := bufio.NewReader(conn)
	enc := json.NewEncoder(conn)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			return
		}
		var req struct {
			ID     int64 `json:"id"`
			Method string
			Params struct {
				Keys  []string `json:"keys"`
				Text  string   `json:"text"`
				Force bool     `json:"force"`
			}
		}
		if json.Unmarshal(line, &req) != nil {
			return
		}
		var result any
		switch req.Method {
		case "terminal.get":
			result = h.term()
		case "terminal.read":
			h.mu.Lock()
			h.reads++
			hold := h.holdRead
			h.mu.Unlock()
			if hold != nil {
				<-hold
			}
			result = map[string]any{"text": h.current().text, "complete": true}
		case "terminal.keys":
			h.mu.Lock()
			// A TUI can read the keys of one call as one chunk of input. The runs sent one key per
			// call, except Claude runs of down.
			if keys := req.Params.Keys; len(keys) > 1 && (h.harness != "claude" || slices.ContainsFunc(keys, func(k string) bool { return k != "down" })) {
				h.sim.refuse("keys " + strings.Join(keys, ",") + " in one call")
			}
			for _, k := range req.Params.Keys {
				h.sent = append(h.sent, k)
				h.sim.key(k)
			}
			h.mu.Unlock()
			result = map[string]any{}
		case "terminal.send":
			h.mu.Lock()
			h.sent = append(h.sent, "text:"+req.Params.Text)
			if req.Params.Force {
				h.sim.paste(req.Params.Text)
			} else {
				h.sim.refuse("an unforced send")
			}
			h.mu.Unlock()
			result = map[string]any{}
		default:
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "no " + req.Method}})
			continue
		}
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}
}

// card runs the live check the chat view runs and returns the card it settles on for the
// transcript's pending question pq.
func (h *askTerminal) card(pq *PendingQuestion) (InteractivePrompt, bool) {
	h.t.Helper()
	h.app.InspectPrompt(h.key, h.term(), true)
	h.waitForRead()
	p, offered, _ := h.app.CachedPrompt(h.key, hc.Terminal{}, pq)
	return p, offered
}

func (h *askTerminal) waitForRead() {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, _, loading := h.app.CachedPrompt(h.key, hc.Terminal{}, nil)
		if !loading && h.app.PromptInspectChecked(h.key) {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatal("the live check never finished")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// tap sends what the chat view sends for req and returns the error the card shows.
func (h *askTerminal) tap(req PromptSubmitRequest) error {
	h.t.Helper()
	res := make(chan error, 1)
	h.app.SubmitPromptChoice(h.key, req, func(err error) { res <- err })
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.ui.Settle()
		select {
		case err := <-res:
			return err
		default:
		}
		if time.Now().After(deadline) {
			h.t.Fatal("the tap never finished")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// askTap is one thing the user does on the card.
type askTap struct {
	pick   string   // tap the option with this label
	tick   []string // multiSelect: leave exactly these ticked and go on
	text   string   // type this into the free-text row and send it
	submit bool     // Review: submit the answers
}

func sameText(a, b string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " "))
}

func (tp askTap) request(t *testing.T, card InteractivePrompt) PromptSubmitRequest {
	t.Helper()
	find := func(match func(PromptOption) bool, what string) int {
		for _, o := range card.Options {
			if match(o) {
				return o.Index
			}
		}
		var labels []string
		for _, o := range card.Options {
			labels = append(labels, o.Label)
		}
		t.Fatalf("the card offers no %s: %q", what, labels)
		return -1
	}
	req := PromptSubmitRequest{Expected: card, RequireBlocked: true}
	switch {
	case tp.submit:
		req.OptionIndex = find(func(o PromptOption) bool { return sameText(o.Label, "Submit answers") }, "Submit answers")
	case tp.text != "":
		req.OptionIndex = find(func(o PromptOption) bool { return o.NeedsText }, "free-text row")
		req.CustomText = tp.text
	case tp.tick != nil:
		req.SelectedIndices = []int{}
		for _, lbl := range tp.tick {
			req.SelectedIndices = append(req.SelectedIndices, find(func(o PromptOption) bool { return sameText(o.Label, lbl) }, lbl))
		}
	default:
		req.OptionIndex = find(func(o PromptOption) bool { return sameText(o.Label, tp.pick) }, tp.pick)
	}
	return req
}

// assertCardShowsTheDialog checks the card asks what the dialog on screen asks, with the boxes the
// screen ticks, or offers Submit answers on the Review screen.
func (h *askTerminal) assertCardShowsTheDialog(card InteractivePrompt) {
	h.t.Helper()
	h.mu.Lock()
	sim := *h.sim
	h.mu.Unlock()
	if sim.review() {
		if !slices.ContainsFunc(card.Options, func(o PromptOption) bool { return sameText(o.Label, "Submit answers") }) {
			h.t.Fatalf("the dialog shows Review, the card offers %+v", card.Options)
		}
		return
	}
	q := sim.qs[sim.step]
	if card.Title != q.Question {
		h.t.Fatalf("the dialog asks %q, the card asks %q", q.Question, card.Title)
	}
	for i, o := range q.Options {
		j := slices.IndexFunc(card.Options, func(c PromptOption) bool { return sameText(c.Label, o.Label) })
		if j < 0 {
			h.t.Fatalf("the card does not offer %q", o.Label)
		}
		if q.MultiSelect && card.Options[j].Checked != sim.checked[sim.step][i] {
			h.t.Fatalf("the screen ticks %q=%v, the card ticks it %v", o.Label, sim.checked[sim.step][i], card.Options[j].Checked)
		}
	}
}

// Each tap on the question card must leave the real dialog recording exactly what was tapped.
func TestQuestionCardTapsRecordWhatTheUserTapped(t *testing.T) {
	for _, c := range []struct {
		name, harness, payload string
		captures               []string
		screens                map[string]string // initial screens captured at other widths
		taps                   []askTap
		want                   [][]string
		noFreeText             bool
	}{
		{name: "Claude single-select, 100 columns", harness: "claude", payload: "p5_english.json",
			captures: []string{"claude-p5-digit"},
			taps:     []askTap{{pick: "SQLite"}}, want: [][]string{{"SQLite"}}},
		{name: "Claude free text, 100 columns", harness: "claude", payload: "p5_english.json",
			captures: []string{"claude-p5-free-text"},
			taps:     []askTap{{text: "hello world"}}, want: [][]string{{"hello world"}}},
		{name: "Claude single-select, 46 columns", harness: "claude", payload: "p5_english.json",
			captures: []string{"claude-p5-digit"}, screens: map[string]string{"q1@1[]": "askq-p5-46.screen.txt"},
			taps: []askTap{{pick: "In-memory LRU"}}, want: [][]string{{"In-memory LRU"}}},
		{name: "Claude CJK, 46 columns", harness: "claude", payload: "p1_single_cjk.json",
			screens: map[string]string{"q1@1[]": "askq-p1-46.screen.txt"},
			taps:    []askTap{{pick: "两列卡片网格"}}, want: [][]string{{"两列卡片网格"}}},
		{name: "Claude CJK, 100 columns", harness: "claude", payload: "p1_single_cjk.json",
			screens: map[string]string{"q1@1[]": "askq-p1-100.screen.txt"},
			taps:    []askTap{{pick: "保持单列，加宽到 720pt"}}, want: [][]string{{"保持单列，加宽到 720pt"}}},
		{name: "Claude CJK, 156 columns", harness: "claude", payload: "p1_single_cjk.json",
			screens: map[string]string{"q1@1[]": "askq-p1-156.screen.txt"},
			taps:    []askTap{{pick: "左侧分组导航 + 右侧详情 (推荐)"}}, want: [][]string{{"左侧分组导航 + 右侧详情 (推荐)"}}},
		{name: "Claude CJK, 200 columns", harness: "claude", payload: "p1_single_cjk.json",
			screens: map[string]string{"q1@1[]": "askq-p1-200.screen.txt"},
			taps:    []askTap{{pick: "两列卡片网格"}}, want: [][]string{{"两列卡片网格"}}},
		{name: "Claude four questions and Review, 46 columns", harness: "claude", payload: "p3_four_tabs.json",
			captures: []string{"claude-p3-four-tabs-46"},
			taps:     []askTap{{pick: "Stockline"}, {pick: "石墨灰"}, {pick: "默认展开"}, {pick: "品牌名 · 页面名"}, {submit: true}},
			want:     [][]string{{"Stockline"}, {"石墨灰"}, {"默认展开"}, {"品牌名 · 页面名"}}},
		{name: "Claude multiSelect then single-select, 100 columns", harness: "claude", payload: "p2_two_multi.json",
			captures: []string{"claude-p2-multi-question"},
			taps:     []askTap{{tick: []string{"代理池"}}, {pick: "界面配置优先 (推荐)"}, {submit: true}},
			want:     [][]string{{"代理池"}, {"界面配置优先 (推荐)"}}},
		{name: "Claude single-select then multiSelect", harness: "claude", payload: "p7_single_then_multi.json",
			captures: []string{"claude-p7"},
			taps:     []askTap{{pick: "Green"}, {tick: []string{"Small", "Large"}}, {submit: true}},
			want:     [][]string{{"Green"}, {"Small", "Large"}}},
		{name: "Claude free text then multiSelect", harness: "claude", payload: "p7_single_then_multi.json",
			captures: []string{"claude-p7-free-text", "claude-p7"},
			taps:     []askTap{{text: "teal please"}, {tick: []string{"Small"}}, {submit: true}},
			want:     [][]string{{"teal please"}, {"Small"}}},
		{name: "Claude one multiSelect question", harness: "claude", payload: "p6_single_multi.json",
			captures: []string{"claude-p6-submit-row"},
			taps:     []askTap{{tick: []string{"插件中心", "离线缓存"}}, {submit: true}},
			want:     [][]string{{"插件中心", "离线缓存"}}},
		{name: "Pi single-select", harness: "pi", payload: "p5_english.json",
			captures: []string{"pi-p5"},
			taps:     []askTap{{pick: "SQLite"}}, want: [][]string{{"SQLite"}}, noFreeText: true},
		{name: "Pi CJK, 46 columns", harness: "pi", payload: "p1_single_cjk.json",
			screens: map[string]string{"q1@1[]": "askpi-p1-46.screen.txt"},
			taps:    []askTap{{pick: "保持单列，加宽到 720pt"}}, want: [][]string{{"保持单列，加宽到 720pt"}}, noFreeText: true},
		{name: "Pi multiSelect then single-select", harness: "pi", payload: "p2_two_multi.json",
			captures: []string{"pi-p2"},
			taps:     []askTap{{tick: []string{"插件中心", "代理池"}}, {pick: "界面配置优先 (推荐)"}, {submit: true}},
			want:     [][]string{{"插件中心", "代理池"}, {"界面配置优先 (推荐)"}}},
		{name: "Pi single-select then multiSelect", harness: "pi", payload: "p7_single_then_multi.json",
			captures: []string{"pi-p7"},
			taps:     []askTap{{pick: "Green"}, {tick: []string{"Small", "Large"}}, {submit: true}},
			want:     [][]string{{"Green"}, {"Small", "Large"}}, noFreeText: true},
		{name: "Pi one multiSelect question", harness: "pi", payload: "p6_single_multi.json",
			captures: []string{"pi-p6"},
			taps:     []askTap{{tick: []string{"代理池"}}}, want: [][]string{{"代理池"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			pq := askqPendingQuestion(t, c.payload)
			frames := askFrames(t, c.harness, pq, c.captures...)
			for state, file := range c.screens {
				frames[state] = askFrame{text: askqFixture(t, file), status: blockedOnQuestion(c.harness)}
			}
			h := startAskTerminal(t, c.harness, pq, frames)
			for i, tap := range c.taps {
				before, _, _, _, _ := h.dialog()
				card, offered := h.card(&pq)
				if !offered {
					t.Fatalf("tap %d: the card fell back to the terminal on dialog state %s", i+1, before)
				}
				h.assertCardShowsTheDialog(card)
				if c.noFreeText && slices.ContainsFunc(card.Options, func(o PromptOption) bool { return o.NeedsText }) {
					t.Fatalf("tap %d: the card offers free text, which no %s run has measured", i+1, c.harness)
				}
				if err := h.tap(tap.request(t, card)); err != nil {
					t.Fatalf("tap %d on %s: %v", i+1, before, err)
				}
			}
			_, done, recorded, unmeasured, sent := h.dialog()
			if !done || !slices.EqualFunc(recorded, c.want, slices.Equal) || len(unmeasured) > 0 {
				t.Fatalf("the dialog recorded submitted=%v %q after keys %q (unmeasured %q), want %q", done, recorded, sent, unmeasured, c.want)
			}
		})
	}
}

// A multiSelect tap leaves exactly the tapped boxes ticked, whatever the screen had ticked before.
func TestQuestionCardMultiSelectUnticksWhatTheUserDidNotTap(t *testing.T) {
	pq := askqPendingQuestion(t, "p6_single_multi.json")
	h := startAskTerminal(t, "claude", pq, askFrames(t, "claude", pq, "claude-p6-submit-row"))
	h.sim.press("1,3")
	card, offered := h.card(&pq)
	if !offered {
		t.Fatal("the card fell back to the terminal with boxes 1 and 3 ticked")
	}
	h.assertCardShowsTheDialog(card)
	if err := h.tap(askTap{tick: []string{"代理池"}}.request(t, card)); err != nil {
		t.Fatal(err)
	}
	if frame, _, got, unmeasured, sent := h.dialog(); frame != "review@1" || !slices.Equal(got[0], []string{"代理池"}) || len(unmeasured) > 0 {
		t.Fatalf("the dialog stands on %s with %q after %q (unmeasured %q), want Review with 代理池 alone", frame, got, sent, unmeasured)
	}
}

// When the dialog moved on after the card was read, a tap on the card must send nothing.
func TestQuestionCardTapOnAMovedDialogSendsNothing(t *testing.T) {
	pq := askqPendingQuestion(t, "p7_single_then_multi.json")
	h := startAskTerminal(t, "claude", pq, askFrames(t, "claude", pq, "claude-p7"))
	card, offered := h.card(&pq)
	if !offered {
		t.Fatal("the card fell back to the terminal on the first question")
	}
	h.sim.press("2") // answered on the computer
	if err := h.tap(askTap{pick: "Blue"}.request(t, card)); err == nil {
		t.Fatal("a tap on a card of a question the dialog has left went through")
	}
	if _, _, recorded, _, sent := h.dialog(); len(sent) > 0 || !slices.Equal(recorded[0], []string{"Green"}) {
		t.Fatalf("the stale tap sent %q, the dialog recorded %q", sent, recorded)
	}
}

// Where the card cannot tie the screen to the transcript's question, or the keys were never
// measured, it must fall back to the terminal instead of offering options.
func TestQuestionCardFallsBackToTheTerminal(t *testing.T) {
	p5 := loadAskCapture(t, "claude-p5-digit").Steps[0].Text
	tooBig, _ := ExtractPendingQuestionFromItems([]ChatTurnItem{{
		ID: "tg", Role: RoleToolGroup,
		Tools: []ChatToolCall{{ID: "toolu_big", Name: "AskUserQuestion", RawInput: encodeQuestionRawInput(json.RawMessage(`{"questions":[{"question":"` + strings.Repeat("x", 17*1024) + `"}]}`))}},
	}})
	for _, c := range []struct {
		name, harness, payload, screen string
		status                         *hc.Status
		pq                             *PendingQuestion
	}{
		{name: "options with previews", harness: "claude", payload: "p4_preview.json", screen: askqFixture(t, "askq-p4-100.screen.txt")},
		{name: "dialog scrolled off a 40x18 terminal", harness: "claude", payload: "p1_single_cjk.json", screen: askqFixture(t, "askq-p1-40x18.screen.txt")},
		{name: "transcript dropped an input over 16KB", harness: "claude", screen: p5, pq: &tooBig},
		{name: "transcript asks another question", harness: "claude", payload: "p1_single_cjk.json", screen: p5},
		{name: "terminal working", harness: "claude", payload: "p5_english.json", screen: p5, status: &hc.Status{State: "working", App: "claude"}},
		{name: "terminal blocked on a permission", harness: "claude", payload: "p5_english.json", screen: p5, status: &hc.Status{State: "blocked", Kind: "permission", App: "claude"}},
		{name: "harness never measured", harness: "codex", payload: "p5_english.json", screen: p5},
	} {
		t.Run(c.name, func(t *testing.T) {
			pq := c.pq
			if pq == nil {
				q := askqPendingQuestion(t, c.payload)
				pq = &q
			}
			status := c.status
			if status == nil {
				status = blockedOnQuestion(c.harness)
			}
			h := startAskTerminal(t, c.harness, *pq, map[string]askFrame{})
			h.show(&askFrame{text: c.screen, status: status})
			if card, offered := h.card(pq); offered {
				t.Fatalf("the card offers %+v", card.Options)
			}
		})
	}
}

// A frame caught mid-redraw must either show no card or the card of the settled screen before it.
func TestQuestionCardNeverStandsOnATransientFrame(t *testing.T) {
	var transients map[string][]string
	if err := json.Unmarshal([]byte(askqFixture(t, "transients.json")), &transients); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		capture, harness, payload string
		before                    []string // keys that reach the settled frame before the transients
	}{
		{"claude-p5-digit.02", "claude", "p5_english.json", nil},
		{"pi-p2.06", "pi", "p2_two_multi.json", []string{"2", "space", "tab", "1"}},
	} {
		t.Run(c.capture, func(t *testing.T) {
			pq := askqPendingQuestion(t, c.payload)
			name, _, _ := strings.Cut(c.capture, ".")
			h := startAskTerminal(t, c.harness, pq, askFrames(t, c.harness, pq, name))
			for _, k := range c.before {
				h.sim.key(k)
			}
			settled, offered := h.card(&pq)
			if !offered {
				frame, _, _, _, _ := h.dialog()
				t.Fatalf("the card fell back to the terminal on the settled frame %s", frame)
			}
			for i, frame := range transients[c.capture] {
				h.show(&askFrame{text: frame, status: blockedOnQuestion(c.harness)})
				card, offered := h.card(&pq)
				if offered && (card.Title != settled.Title || card.Fingerprint != settled.Fingerprint) {
					t.Fatalf("transient frame %d gives the card %q %+v, the settled one %q %+v", i, card.Title, card.Options, settled.Title, settled.Options)
				}
			}
		})
	}
}

// The transcript can show the question after the screen read began. The card must follow it
// without waiting for another read.
func TestQuestionCardFollowsTheTranscriptArrivingDuringARead(t *testing.T) {
	pq := askqPendingQuestion(t, "p5_english.json")
	h := startAskTerminal(t, "claude", pq, askFrames(t, "claude", pq, "claude-p5-digit"))
	hold := make(chan struct{})
	h.mu.Lock()
	h.holdRead = hold
	h.mu.Unlock()
	// The read starts before the chat view has seen the transcript's question.
	h.app.InspectPrompt(h.key, h.term(), false)
	h.mu.Lock()
	h.holdRead = nil
	h.mu.Unlock()
	close(hold)
	h.waitForRead()
	if card, offered, _ := h.app.CachedPrompt(h.key, hc.Terminal{}, &pq); !offered || card.Title != pq.Questions[0].Question {
		t.Fatalf("after the read the card is offered=%v %q, want the transcript's question", offered, card.Title)
	}
}

// On the phone, the chat view of a Claude Code session waiting on AskUserQuestion shows the
// question card, and tapping through it answers the dialog on the computer.
func TestChatQuestionCardAnswersTheDialog(t *testing.T) {
	for _, late := range []bool{false, true} {
		name := "transcript first"
		if late {
			// Claude Code blocks on the question up to 0.11s before the tool_use reaches the transcript.
			name = "transcript after the screen read"
		}
		t.Run(name, func(t *testing.T) { chatQuestionCardAnswersTheDialog(t, late) })
	}
}

func chatQuestionCardAnswersTheDialog(t *testing.T, late bool) {
	pq := askqPendingQuestion(t, "p7_single_then_multi.json")
	input, _ := json.Marshal(json.RawMessage(askqFixture(t, "p7_single_then_multi.json")))
	var ui *uiController
	h := startAskTerminalWith(t, "claude", pq, askFrames(t, "claude", pq, "claude-p7"), func(cx *core.Scope, a *App) core.Node {
		node, ctrl := rootWithController(cx, a)
		ui = ctrl
		return node
	})
	const transcript = "::/Users/dev/.claude/projects/-repo/sess-askq.jsonl"
	toolUse := `{"type":"assistant","uuid":"a1","message":{"id":"m1","model":"claude-haiku-5-5","role":"assistant","content":[{"type":"tool_use","id":"toolu_askq","name":"AskUserQuestion","input":` + string(input) + `}]}}`
	lines := []string{`{"type":"user","uuid":"u1","message":{"role":"user","content":"Pick the badge"}}`}
	if !late {
		lines = append(lines, toolUse)
	}
	fb := &fakeTranscriptBackend{
		terms: map[TermKey]AggregatedTerminal{h.key: {Key: h.key, Terminal: h.term()}},
		files: map[string][]string{
			"::/Users/dev/.claude/sessions/34488.json": {`{"pid":34488,"sessionId":"sess-askq","cwd":"/repo"}`},
			transcript: lines,
		},
	}
	h.app.transcriptResolver.SetHome("mac", "", "/Users/dev")
	h.app.SetTranscriptBackend(fb)
	ui.openSession(h.app.cx, h.key)
	h.ui.Settle()
	if chat := ui.activeChat.Get(); chat != nil {
		_ = chat.RefreshSync(t.Context())
	}
	if late {
		h.waitForRead()
		h.ui.Settle()
		if h.ui.Exists("id:chat-prompt-card-mac::t1") {
			t.Fatal("the card stands before the transcript has a question")
		}
		fb.mu.Lock()
		fb.files[transcript] = append(fb.files[transcript], toolUse)
		fb.mu.Unlock()
		if chat := ui.activeChat.Get(); chat != nil {
			_ = chat.RefreshSync(t.Context())
		}
	}

	h.ui.WaitFor("id:chat-prompt-card-mac::t1 >> text:Which color should the badge use?", 5*time.Second)
	h.ui.Press("id:prompt-opt-mac::t1-1")
	h.ui.WaitFor("id:chat-prompt-card-mac::t1 >> text:Which sizes should we ship?", 5*time.Second)
	h.ui.Press("id:prompt-opt-mac::t1-0")
	h.ui.Press("id:prompt-opt-mac::t1-2")
	h.ui.Press("id:prompt-multi-submit-mac::t1")
	h.ui.WaitFor("id:chat-prompt-card-mac::t1 >> text:Submit answers", 5*time.Second)
	h.ui.Press("id:prompt-opt-mac::t1-0")
	h.ui.WaitUntil(5*time.Second, func() bool {
		_, done, _, _, _ := h.dialog()
		return done
	})
	if _, _, recorded, unmeasured, sent := h.dialog(); !slices.EqualFunc(recorded, [][]string{{"Green"}, {"Small", "Large"}}, slices.Equal) || len(unmeasured) > 0 {
		t.Fatalf("the dialog recorded %q after %q (unmeasured %q)", recorded, sent, unmeasured)
	}
}

// A real question dialog is never offered as a permission card, even when the status does not say
// question: its rows would answer without the transcript's question behind them.
func TestRealQuestionScreensNeverParseAsAPermission(t *testing.T) {
	screens := map[string]string{}
	files, _ := filepath.Glob(filepath.Join("testdata", "askq", "*.txt"))
	for _, f := range files {
		screens[filepath.Base(f)] = askqFixture(t, filepath.Base(f))
	}
	captures, _ := filepath.Glob(filepath.Join("testdata", "askq", "*.keys.json"))
	for _, f := range captures {
		name := strings.TrimSuffix(filepath.Base(f), ".keys.json")
		for i, s := range loadAskCapture(t, name).Steps {
			if s.Status != nil && s.Status.Kind == "question" {
				screens[fmt.Sprintf("%s.%02d", name, i)] = s.Text
			}
		}
	}
	var transients map[string][]string
	if err := json.Unmarshal([]byte(askqFixture(t, "transients.json")), &transients); err != nil {
		t.Fatal(err)
	}
	for name, frames := range transients {
		for i, f := range frames {
			screens[fmt.Sprintf("%s transient %d", name, i)] = f
		}
	}
	if len(screens) < 40 {
		t.Fatalf("only %d question screens found", len(screens))
	}
	for name, screen := range screens {
		for _, harness := range []string{"claude", "pi"} {
			for _, statusKind := range []string{"", "permission"} {
				if p, ok := ParseInteractivePrompt(screen, harness, statusKind); ok {
					t.Errorf("%s (%s, status %q) parses as a permission card offering %+v", name, harness, statusKind, p.Options)
				}
			}
		}
	}
}
