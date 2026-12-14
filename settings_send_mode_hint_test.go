package main

import "testing"

// The busy-agent setting says plainly what each choice does, for every agent it applies to.
func TestSettingsSendModeHintPlain(t *testing.T) {
	h, _ := openSettings(t)
	h.Find("text:排队等这一轮做完，插队马上送到")
	if n := len(h.Query("text:/可核对/")); n != 0 {
		t.Fatal("the hint still speaks of a checkable queued message")
	}
}
