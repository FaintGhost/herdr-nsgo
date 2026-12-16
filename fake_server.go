package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"sync"
)

// The fake core below is test support. It lives here, not in a _test file, because this package's
// own tests and the app's tests both drive a Client against it; it takes the one method of
// *testing.T it uses, so nothing here imports the testing package.

// fakeFramedServer speaks the verified herdr-core 9-byte LE framed protocol over net.Pipe.
func fakeFramedServer(t interface{ Helper() }, srv net.Conn, onRPC func(method string, params json.RawMessage, writeFrame func(ch uint32, kind FrameKind, body []byte)) (any, error), onStreamFrame func(ch uint32, kind FrameKind, body []byte)) {
	t.Helper()
	fakeFramedServerAs(t, srv, "core-test-1", onRPC, onStreamFrame)
}

// fakeFramedServerAs is fakeFramedServer for the core whose hello names coreID.
func fakeFramedServerAs(t interface{ Helper() }, srv net.Conn, coreID string, onRPC func(method string, params json.RawMessage, writeFrame func(ch uint32, kind FrameKind, body []byte)) (any, error), onStreamFrame func(ch uint32, kind FrameKind, body []byte)) {
	t.Helper()
	go func() {
		defer srv.Close()
		// 1. Read newline-delimited hello line.
		var helloLine []byte
		buf := make([]byte, 1)
		for {
			n, err := srv.Read(buf)
			if err != nil {
				return
			}
			if n > 0 {
				helloLine = append(helloLine, buf[0])
				if buf[0] == '\n' {
					break
				}
			}
		}
		var helloReq struct {
			ID     int64 `json:"id"`
			Params struct {
				Framed bool `json:"framed"`
			} `json:"params"`
		}
		_ = json.Unmarshal(helloLine, &helloReq)
		helloResp, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      helloReq.ID,
			"result": map[string]any{
				"generation": 1,
				"framed":     helloReq.Params.Framed,
				"features":   []string{"framed", "attach", "events", "put_chunks"},
				"core":       map[string]any{"id": coreID, "name": "test-core"},
			},
		})
		_, _ = srv.Write(append(helloResp, '\n'))

		// Handlers may write from their own goroutines; one locked Write per frame
		// keeps a header and its body together.
		var writeMu sync.Mutex
		writeFrame := func(ch uint32, kind FrameKind, body []byte) {
			frame := make([]byte, 9+len(body))
			binary.LittleEndian.PutUint32(frame[0:4], ch)
			frame[4] = byte(kind)
			binary.LittleEndian.PutUint32(frame[5:9], uint32(len(body)))
			copy(frame[9:], body)
			writeMu.Lock()
			_, _ = srv.Write(frame)
			writeMu.Unlock()
		}

		// 2. Read framed requests.
		var hdr [9]byte
		for {
			if _, err := io.ReadFull(srv, hdr[:]); err != nil {
				return
			}
			ch := binary.LittleEndian.Uint32(hdr[0:4])
			kind := FrameKind(hdr[4])
			ln := binary.LittleEndian.Uint32(hdr[5:9])
			body := make([]byte, ln)
			if ln > 0 {
				if _, err := io.ReadFull(srv, body); err != nil {
					return
				}
			}
			if ch == 0 && kind == FrameData {
				var req struct {
					ID     int64           `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if json.Unmarshal(body, &req) != nil {
					continue
				}
				res, err := onRPC(req.Method, req.Params, writeFrame)
				if err != nil {
					resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": err.Error()}})
					writeFrame(0, FrameData, resp)
				} else {
					resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
					writeFrame(0, FrameData, resp)
				}
				continue
			}
			if onStreamFrame != nil {
				onStreamFrame(ch, kind, body)
			}
		}
	}()
}
