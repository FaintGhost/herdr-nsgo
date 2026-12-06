package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// askqDialog is a question dialog as the question card meets it: the screen the terminal shows,
// the AskUserQuestion input the transcript holds, and the dialog's real rows with the row ❯ is on.
type askqDialog struct {
	name    string
	screen  string
	payload string
	rows    []string
	cursor  int
	// mustOffer means the card must offer this dialog's options. Otherwise it may also fall back to
	// "进入终端处理".
	mustOffer bool
}

func askqFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "askq", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Claude Code 2.1.337 at 46 columns wraps its footer, so a lone "cancel" line closes the dialog and
// the rule above "Chat about this" hides the real options from the screen parser.
func askqNarrowDialogs(t *testing.T) []askqDialog {
	return []askqDialog{
		{
			name:    "p5 English, 46 columns",
			screen:  askqFixture(t, "askq-p5-46.screen.txt"),
			payload: askqFixture(t, "p5_english.json"),
			rows:    []string{"In-memory LRU", "SQLite", "Type something.", "Chat about this"},
		},
		{
			name:    "p1 Chinese, 46 columns",
			screen:  askqFixture(t, "askq-p1-46.screen.txt"),
			payload: askqFixture(t, "p1_single_cjk.json"),
			rows:    []string{"左侧分组导航 + 右侧详情 (推荐)", "两列卡片网格", "保持单列，加宽到 720pt", "Type something.", "Chat about this"},
		},
	}
}

func TestQuestionCardTapAnswersTheOptionItShows(t *testing.T) {
	dialogs := append(askqNarrowDialogs(t),
		askqDialog{
			name:      "review after a multi-select, 100 columns",
			screen:    askqFixture(t, "askk-c-smulti.05.txt"),
			payload:   askqFixture(t, "p6_single_multi.json"),
			rows:      []string{"Submit answers", "Cancel"},
			mustOffer: true,
		},
		// Synthetic: no 2.1.337 capture parses as a question, so this is the p5 dialog laid out
		// the way the parser reads correctly.
		askqDialog{
			name: "p5 English, one block",
			screen: strings.Join([]string{
				" ☐ Cache",
				"",
				"Which caching layer should we use?",
				"",
				"❯ 1. In-memory LRU",
				"     Zero dependencies, fast",
				"  2. SQLite",
				"     Persists across restarts",
				"  3. Type something.",
				"  4. Chat about this",
				"",
				"Enter to select · ↑/↓ to navigate · Esc to cancel",
			}, "\n"),
			payload:   askqFixture(t, "p5_english.json"),
			rows:      []string{"In-memory LRU", "SQLite", "Type something.", "Chat about this"},
			mustOffer: true,
		},
	)
	for _, d := range dialogs {
		t.Run(d.name, func(t *testing.T) {
			h := startQuestionCardApp(t, d.screen)
			pq := askqPendingQuestion(t, d.payload)
			card, offered := h.inspect(t, &pq)
			if d.mustOffer && !offered {
				t.Fatalf("the card fell back to the terminal, want it to offer %q", d.rows)
			}
			if offered {
				assertTapsAnswerTheirOwnRow(t, d, card, h.term)
			}
		})
	}
}

// The card can be read before the transcript shows the question. Once it does, a re-read that fails
// must not keep that earlier card.
func TestQuestionCardReadFailureDropsCardTheTranscriptContradicts(t *testing.T) {
	for _, d := range askqNarrowDialogs(t) {
		t.Run(d.name, func(t *testing.T) {
			h := startQuestionCardApp(t, d.screen)
			h.inspect(t, nil)
			h.failReads.Store(true)
			pq := askqPendingQuestion(t, d.payload)
			if card, offered := h.inspect(t, &pq); offered {
				assertTapsAnswerTheirOwnRow(t, d, card, h.term)
			}
		})
	}
}

// assertTapsAnswerTheirOwnRow taps each option the card offers, plays the keys that reach the
// terminal against the dialog's real rows, and fails when Enter lands on a row the option does not name.
func assertTapsAnswerTheirOwnRow(t *testing.T, d askqDialog, card InteractivePrompt, term Terminal) {
	t.Helper()
	for i, opt := range card.Options {
		tr := &fakePromptTransport{term: term, screen: d.screen}
		_ = DriveInteractivePrompt(context.Background(), tr, term.Address, PromptSubmitRequest{Expected: card, OptionIndex: i})
		row := d.cursor
		for _, k := range flattenKeyBatches(tr.keysSent) {
			switch k {
			case "down":
				row = min(row+1, len(d.rows)-1)
			case "up":
				row = max(row-1, 0)
			case "enter":
				if !strings.EqualFold(d.rows[row], opt.Label) {
					t.Errorf("tapping card option %q sends %v, which answers %q", opt.Label, tr.keysSent, d.rows[row])
				}
			}
		}
	}
}

func askqPendingQuestion(t *testing.T, payload string) PendingQuestion {
	t.Helper()
	pq, ok := ExtractPendingQuestionFromItems([]ChatTurnItem{{
		ID:    "tg",
		Role:  RoleToolGroup,
		Tools: []ChatToolCall{{ID: "toolu_askq", Name: "AskUserQuestion", RawInput: payload}},
	}})
	if !ok || len(pq.Questions) == 0 {
		t.Fatalf("the transcript holds no pending question: %+v", pq)
	}
	return pq
}

type questionCardApp struct {
	app       *App
	key       TermKey
	term      Terminal
	failReads atomic.Bool
}

// startQuestionCardApp runs the app against one machine whose blocked Claude Code terminal shows screen.
func startQuestionCardApp(t *testing.T, screen string) *questionCardApp {
	t.Helper()
	h := &questionCardApp{
		key: TermKey{InstanceID: "mac", Addr: "t1"},
		term: Terminal{
			Address:    "t1",
			State:      "live",
			Status:     &Status{State: "blocked", Kind: "question", App: "claude-code"},
			Foreground: &Foreground{Name: "2.1.337", Argv: []string{"claude"}},
		},
	}
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		h.app = NewApp(cx)
		return core.View{}
	}, nsgotest.Size(390, 844))
	h.app.pool = NewCorePool(nil, nil)

	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() { clientConn.Close(); serverConn.Close() })
	go func() {
		br := bufio.NewReader(serverConn)
		enc := json.NewEncoder(serverConn)
		for {
			line, err := br.ReadBytes('\n')
			if err != nil {
				return
			}
			var req struct {
				ID     int64  `json:"id"`
				Method string `json:"method"`
			}
			if json.Unmarshal(line, &req) != nil {
				return
			}
			if req.Method != "terminal.read" || h.failReads.Load() {
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": "read failed"}})
				continue
			}
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"text": screen, "complete": true}})
		}
	}()
	done := make(chan struct{})
	close(done)
	h.app.pool.workers = map[string]*coreWorker{
		"mac": {host: Host{ID: "mac", Label: "mac"}, client: NewClient(clientConn), cancel: func() {}, done: done},
	}
	h.app.SeedSnapshots([]InstanceSnapshot{{InstanceID: "mac", InstanceName: "mac", Online: true, Terminals: []Terminal{h.term}}})
	return h
}

// inspect runs the live check the chat view runs on a blocked terminal and returns the card it settles on.
func (h *questionCardApp) inspect(t *testing.T, pq *PendingQuestion) (InteractivePrompt, bool) {
	t.Helper()
	h.app.InspectPrompt(h.key, h.term, pq, true)
	deadline := time.Now().Add(5 * time.Second)
	for {
		card, offered, loading := h.app.CachedPrompt(h.key)
		if !loading && h.app.PromptInspectChecked(h.key) {
			return card, offered
		}
		if time.Now().After(deadline) {
			t.Fatal("the live check never finished")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
