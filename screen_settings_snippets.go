package main

import (
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// settingsSnippetsScreen manages the snippets (the settings-redesign board's snip-a): a list with
// "+" in the header, and one sheet that adds or edits a snippet. Deleting is in that sheet only.
func (u *uiController) settingsSnippetsScreen(cx *core.Scope) core.Node {
	a := u.app
	editing := core.NewSignal(cx, false)
	editID := ""
	label := core.NewSignal(cx, "")
	text := core.NewSignal(cx, "")
	binding := core.NewSignal(cx, false)

	edit := func(sn Snippet) {
		editID = sn.ID
		label.Set(sn.Label)
		text.Set(sn.Text)
		binding.Set(sn.Binding)
		editing.Set(true)
	}
	closeSheet := func() { editing.Set(false) }

	list := core.Each(
		a.snippets.Get,
		func(s Snippet) string { return s.ID },
		func(cx *core.Scope, item func() Snippet, idx func() int) core.Node {
			return core.View{Children: []core.Node{
				core.Show{When: func() bool { return idx() > 0 }, Then: func(cx *core.Scope) core.Node { return InsetDivider(cx, a, 14) }},
				settingsCodeRow(cx, a, "snippet-row-"+item().ID,
					func() string { return item().Label },
					func() string { return firstLineOf(item().Text) },
					func() { edit(item()) }),
			}}
		},
	)

	return core.View{
		Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinHeight: core.Pt(0)},
		Children: []core.Node{
			settingsSubpage(cx, a, "snippets", "常用短语", func() { u.subPage.Set("settings") },
				IconTap(cx, a, "snippets-add-btn", "添加短语", iconPlus, func() { edit(Snippet{}) }),
				core.View{Style: core.Style{Gap: Tokens.Space2}, Children: []core.Node{
					core.Show{
						When: func() bool { return len(a.snippets.Get()) > 0 },
						Then: func(cx *core.Scope) core.Node { return GroupCard(cx, a, "", []core.Node{list}) },
						Else: func(cx *core.Scope) core.Node {
							return EmptyStateCard(cx, a, "还没有常用短语", "点右上角的 + 添加一条。", "", "", nil)
						},
					},
					settingsNote(cx, a, "在聊天输入框上方的短语栏里点一下就发送。"),
				}},
			),
			core.Show{When: editing.Get, Then: func(cx *core.Scope) core.Node {
				title := "添加短语"
				if editID != "" {
					title = "编辑短语"
				}
				body := []core.Node{
					ui.Input{TestID: "snippet-label-input", Placeholder: "名称，例如 跑测试", Value: label.Get, OnChange: label.Set},
					ui.Input{TestID: "snippet-text-input", Placeholder: "发送的内容：文字、命令，或按键如 C-b", Value: text.Get, OnChange: text.Set},
					GroupCard(cx, a, "", []core.Node{
						settingsToggleRow(cx, a, "snippet-binding", "作为按键发送", "按 C-b、S-t 这类按键组合发给终端", binding.Get, binding.Set),
					}),
					ActionButton(cx, a, "snippet-save-btn", "保存", ActionPrimary, func() {
						if strings.TrimSpace(text.Get()) == "" {
							a.notifyToast("先填要发送的内容")
							return
						}
						if binding.Get() {
							if _, err := terminalBinding(text.Get()); err != nil {
								a.notifyToast("作为按键发送时，内容要是按键组合，如 C-b d：" + err.Error())
								return
							}
						}
						a.SaveSnippet(Snippet{ID: editID, Label: strings.TrimSpace(label.Get()), Text: text.Get(), Binding: binding.Get()})
						closeSheet()
					}),
				}
				if editID != "" {
					id := editID
					body = append(body, ActionButton(cx, a, "snippet-delete-btn", "删除这条短语", ActionDanger, func() {
						a.DeleteSnippet(id)
						closeSheet()
					}))
				}
				return SheetModal(cx, a, "snippet-sheet", title, "snippet-sheet-close", closeSheet, body)
			}},
		},
	}
}

// firstLineOf is a snippet's first line, for its row.
func firstLineOf(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i] + " …"
	}
	return s
}
