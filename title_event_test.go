package main

import (
	"encoding/json"
	"testing"
)

func TestTitleEventText(t *testing.T) {
	for _, c := range []struct {
		data  string
		title string
		ok    bool
	}{
		{`"bare"`, "bare", true},
		{`{"title":"wrapped"}`, "wrapped", true},
		{`{"title":null}`, "", true},
		{`{"other":1}`, "", false},
		{`42`, "", false},
	} {
		got, ok := titleEventText(json.RawMessage(c.data))
		if got != c.title || ok != c.ok {
			t.Errorf("titleEventText(%s) = %q, %v; want %q, %v", c.data, got, ok, c.title, c.ok)
		}
	}
}
