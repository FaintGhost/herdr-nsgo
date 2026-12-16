package main

import (
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// The machine form says whether it adds a new machine or edits a saved one.
func TestInstanceFormTitleAddOrEdit(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		_, root := testSeededApp(cx)
		return root
	}, nsgotest.Size(390, 844))
	h.Press("id:tab-instances")
	h.Press("id:instances-add-btn")
	h.WaitFor("id:instance-form", 3*time.Second)
	h.Find("id:instance-form >> text:添加 SSH 实例")
	h.Press("id:instance-form-close")
	h.WaitForGone("id:instance-form", 3*time.Second)
	h.ScrollIntoView("id:inst-edit-kr")
	h.Press("id:inst-edit-kr")
	h.WaitFor("id:instance-form", 3*time.Second)
	h.Find("id:instance-form >> text:编辑 SSH 实例")
	if n := len(h.Query("text:/添加 \\/ 编辑/")); n != 0 {
		t.Fatal("the form still calls itself add / edit")
	}
}

func TestIsSavedHost(t *testing.T) {
	saved := []hc.Host{{ID: "kr", Label: "kr-prod", Target: "1.2.3.4:22"}, {Label: "mac", Target: "5.6.7.8:22"}}
	for _, tc := range []struct {
		h    hc.Host
		want bool
	}{
		{hc.Host{UseLocalKey: true}, false},
		{hc.Host{ID: "kr", Label: "kr-prod", Target: "1.2.3.4:22"}, true},
		{hc.Host{Label: "mac", Target: "5.6.7.8:22"}, true},
		{hc.Host{Label: "us-contabo", Target: "100.70.1.2:22"}, false},
	} {
		if got := isSavedHost(saved, tc.h); got != tc.want {
			t.Errorf("isSavedHost(%+v) = %v, want %v", tc.h, got, tc.want)
		}
	}
}

// Deleting a saved machine asks first, since it drops its saved login on this device; cancelling keeps it.
func TestInstanceDeleteAsksFirst(t *testing.T) {
	var app *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, root := testSeededApp(cx)
		app = a
		return root
	}, nsgotest.Size(390, 844), nsgotest.PendingAlerts())
	saved := func() bool {
		for _, s := range app.Hosts() {
			if s.EffectiveID() == "kr" {
				return true
			}
		}
		return false
	}
	h.Press("id:tab-instances")
	h.ScrollIntoView("id:inst-delete-kr")
	h.Press("id:inst-delete-kr")
	alerts := h.Alerts()
	if len(alerts) != 1 || alerts[0].Title != "删除「kr-prod」？" {
		t.Fatalf("delete did not ask first: %+v", alerts)
	}
	h.Answer(1) // 取消
	if !saved() {
		t.Fatal("cancelling the alert deleted the machine")
	}
	h.Press("id:inst-delete-kr")
	h.Answer(0) // 删除
	if saved() {
		t.Fatal("confirming did not delete the machine")
	}
}
