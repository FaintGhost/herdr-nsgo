package main

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// A terminal whose screen already holds bytes (kept from before, or a re-attach) still drops its
// 「正在连接」 line once the new stream delivers: found by the e2e run against a real core, where the
// line stayed over the terminal's live output.
func TestReattachClearsConnectingLine(t *testing.T) {
	cli, srv := net.Pipe()
	hc.FakeFramedServer(t, srv, func(method string, _ json.RawMessage, writeFrame func(uint32, hc.FrameKind, []byte)) (any, error) {
		if method == "terminal.attach" {
			go func() {
				time.Sleep(10 * time.Millisecond)
				writeFrame(1, hc.FrameData, []byte("bash-5.2# "))
			}()
			return hc.AttachResult{Channel: 1, Terminal: hc.Terminal{Address: "t1", Cols: 80, Rows: 24}}, nil
		}
		return map[string]any{}, nil
	}, nil)
	client := hc.NewClient(cli)
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := client.HelloFramed(ctx); err != nil {
		t.Fatal(err)
	}

	var st *SessionTerminal
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		st = NewSessionTerminal(cx, TermKey{InstanceID: "kr", Addr: "t1"}, 80, 24, false, nil, false)
		return core.View{}
	})
	defer st.Close()
	st.Feed([]byte("output kept from before\r\n"))
	st.SetDiag("正在连接 t1…")
	h.Settle()

	stream, res, err := client.Attach(ctx, hc.AttachParams{Terminal: "t1", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	st.Attach(stream, res.Terminal.Cols, res.Terminal.Rows)
	h.WaitUntil(3*time.Second, func() bool { return st.diag.Get() == "" })
}
