package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/herdr/herdr-nsgo/hc"
)

// file.read refuses a file over 64 MB ("<path> is over 64 MB"), and a long Claude session's
// transcript grows past that. Such a file is read through the machine's shell instead, with
// file.read's answer and errors, so every reader of transcripts keeps working by line numbers.

// isFileTooBigErr reports file.read's refusal of a file for its size.
func isFileTooBigErr(err error) bool {
	var rpcErr *hc.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Kind() == "invalid_params" &&
		strings.Contains(rpcErr.Message, " is over ") && strings.HasSuffix(rpcErr.Message, " MB")
}

// bigFileLine reads path, offset and limit from stdin, prints the file's line count, then those lines.
const bigFileLine = `IFS= read -r f && IFS= read -r o && IFS= read -r l && n=$(wc -l < "$f") && echo $n && tail -n +"$o" -- "$f" | head -n "$l"`

// readLinesByShell answers p as file.read would, by running bigFileLine on p.On. Output cut short
// by exec's size cap ends at its last whole line, as file.read's 8 MB cap does.
func readLinesByShell(ctx context.Context, exec func(context.Context, hc.ExecParams) (hc.ExecResult, error), p hc.FileReadParams) (hc.FileReadResult, error) {
	offset := max(p.Offset, 1)
	limit := p.Limit
	if limit <= 0 {
		limit = 1 << 30 // file.read's "all"; exec's size cap still ends it
	}
	input := fmt.Sprintf("%s\n%d\n%d\n", p.Path, offset, limit)
	res, err := exec(ctx, hc.ExecParams{On: p.On, Cwd: p.Cwd, Line: bigFileLine, Input: base64.StdEncoding.EncodeToString([]byte(input)), Timeout: 30})
	if err != nil {
		return hc.FileReadResult{}, err
	}
	out, err := base64.StdEncoding.DecodeString(res.Stdout)
	if err != nil {
		return hc.FileReadResult{}, fmt.Errorf("reading %s: %w", p.Path, err)
	}
	if res.Code == nil || *res.Code != 0 {
		errText, _ := base64.StdEncoding.DecodeString(res.Stderr)
		return hc.FileReadResult{}, fmt.Errorf("reading %s: %s", p.Path, strings.TrimSpace(string(errText)))
	}
	countLine, text, _ := strings.Cut(string(out), "\n")
	total, err := strconv.Atoi(strings.TrimSpace(countLine))
	if err != nil {
		return hc.FileReadResult{}, fmt.Errorf("reading %s: no line count in %q", p.Path, countLine)
	}
	if offset > total {
		e := &hc.RPCError{Code: -32602, Message: fmt.Sprintf("offset %d: the file has %d lines", offset, total)}
		e.Data.Kind = "invalid_params"
		return hc.FileReadResult{}, e
	}
	if res.Truncated {
		if cut := strings.LastIndexByte(text, '\n'); cut >= 0 {
			text = text[:cut+1]
		} else {
			text = ""
		}
	}
	n := strings.Count(text, "\n")
	return hc.FileReadResult{Text: text, First: offset, Last: offset + n - 1, Lines: total}, nil
}
