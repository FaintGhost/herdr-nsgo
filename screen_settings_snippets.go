package main

import (
	"strings"

	"github.com/nsgo-dev/nsgo/core"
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
		Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
		Children: []core.Node{
			settingsSubpage(cx, a, "snippets", tr().SettingsSnippets(), func() { u.subPage.Set("settings") },
				IconTap(cx, a, "snippets-add-btn", tr().SettingsSnippetAdd(), iconPlus, func() { edit(Snippet{}) }),
				core.View{Style: core.Style{Gap: Tokens.Space2}, Children: []core.Node{
					core.Show{
						When: func() bool { return len(a.snippets.Get()) > 0 },
						Then: func(cx *core.Scope) core.Node { return GroupCard(cx, a, "", []core.Node{list}) },
						Else: func(cx *core.Scope) core.Node {
							return EmptyStateCard(cx, a, tr().SettingsSnippetsEmpty(), tr().SettingsSnippetsEmptyHint(), "", "", nil)
						},
					},
					settingsNote(cx, a, tr().SettingsSnippetsNote()),
				}},
			),
			core.Presence{When: editing.Get, Then: func(cx *core.Scope) core.Node {
				title := tr().SettingsSnippetAdd()
				if editID != "" {
					title = tr().SettingsSnippetEdit()
				}
				body := []core.Node{
					settingsField(cx, a, "snippet-label-input", tr().SettingsSnippetName(), tr().SettingsSnippetNamePlaceholder(), false, label.Get, label.Set),
					settingsField(cx, a, "snippet-text-input", tr().SettingsSnippetText(), "git status", true, text.Get, text.Set),
					GroupCard(cx, a, "", []core.Node{
						settingsToggleRow(cx, a, "snippet-binding", tr().SettingsSnippetAsKeys(), tr().SettingsSnippetAsKeysHint(), binding.Get, binding.Set),
					}),
					ActionButton(cx, a, "snippet-save-btn", tr().CommonSave(), ActionPrimary, func() {
						if strings.TrimSpace(text.Get()) == "" {
							a.notifyToastWithKind(tr().SettingsSnippetTextRequired(), toastWarn)
							return
						}
						if binding.Get() {
							if _, err := terminalBinding(text.Get()); err != nil {
								a.notifyToastWithKind(tr().SettingsSnippetBadKeys(err.Error()), toastError)
								return
							}
						}
						a.SaveSnippet(Snippet{ID: editID, Label: strings.TrimSpace(label.Get()), Text: text.Get(), Binding: binding.Get()})
						closeSheet()
					}),
				}
				if editID != "" {
					id := editID
					body = append(body, settingsDangerLink(cx, a, "snippet-delete-btn", tr().SettingsSnippetDelete(), func() {
						a.DeleteSnippet(id)
						closeSheet()
					}))
				}
				return SheetModalFixed(cx, a, "snippet-sheet", title, "snippet-sheet-close", closeSheet, body, nil, nil)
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
