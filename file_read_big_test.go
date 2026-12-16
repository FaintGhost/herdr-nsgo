package main

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/herdr/herdr-nsgo/hc"
)

// localExec runs an ExecParams line in a real shell here, as machine.exec would on a machine.
func localExec(maxOut int) func(context.Context, hc.ExecParams) (hc.ExecResult, error) {
	return func(ctx context.Context, p hc.ExecParams) (hc.ExecResult, error) {
		in, _ := base64.StdEncoding.DecodeString(p.Input)
		cmd := exec.CommandContext(ctx, "sh", "-c", p.Line)
		cmd.Stdin = strings.NewReader(string(in))
		out, err := cmd.Output()
		code := int32(0)
		if err != nil {
			code = 1
		}
		truncated := maxOut > 0 && len(out) > maxOut
		if truncated {
			out = out[:maxOut]
		}
		return hc.ExecResult{Code: &code, Stdout: base64.StdEncoding.EncodeToString(out), Truncated: truncated}, nil
	}
}

// A file file.read refuses for its size reads by line through the shell, with file.read's answers:
// the window asked for, the file's line count, and its past-the-end and empty-file errors.
func TestReadLinesByShellAnswersAsFileRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte("one\ntwo\nthree\nfour\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	fr, err := readLinesByShell(ctx, localExec(0), hc.FileReadParams{Path: path, Offset: 2, Limit: 2})
	if err != nil || fr.Text != "two\nthree\n" || fr.First != 2 || fr.Last != 3 || fr.Lines != 4 {
		t.Fatalf("lines 2-3: %+v %v", fr, err)
	}
	_, err = readLinesByShell(ctx, localExec(0), hc.FileReadParams{Path: path, Offset: 9, Limit: 1})
	if !isOffsetPastEOF(err, 9) {
		t.Fatalf("past the end: %v, want file.read's past-EOF error", err)
	}
	empty := filepath.Join(t.TempDir(), "e.jsonl")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = readLinesByShell(ctx, localExec(0), hc.FileReadParams{Path: empty, Offset: 1, Limit: 1}); !isEmptyFileOffsetErr(err) {
		t.Fatalf("empty file: %v, want file.read's empty-file error", err)
	}
	// exec's cap cuts "three" in half: the answer ends at the last whole line.
	fr, err = readLinesByShell(ctx, localExec(len("4\none\ntwo\nth")), hc.FileReadParams{Path: path, Offset: 1, Limit: 4})
	if err != nil || fr.Text != "one\ntwo\n" || fr.Last != 2 {
		t.Fatalf("cut short: %+v %v", fr, err)
	}
}

// file.read's refusal of a big file, as herdr-core words it, sends the read to the shell; other
// invalid_params errors do not.
func TestFileTooBigErrMatchesCoreRefusal(t *testing.T) {
	big := &hc.RPCError{Code: -32602, Message: "/root/.claude/projects/x/d6358249.jsonl is over 64 MB"}
	big.Data.Kind = "invalid_params"
	past := &hc.RPCError{Code: -32602, Message: "offset 50: the file has 1 lines"}
	past.Data.Kind = "invalid_params"
	if !isFileTooBigErr(big) || isFileTooBigErr(past) || isFileTooBigErr(errors.New("is over 64 MB")) {
		t.Fatal("isFileTooBigErr does not tell core's size refusal apart")
	}
}
