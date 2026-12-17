package main

import (
	"runtime"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
)

// textPick is text a long press opened for reading and copying, whole or in part.
//
// A long press on a chat message or on the terminal opens it in a sheet whose read-only
// field is the platform's own text field, so Android's handles, Select all and Copy work
// there whatever the message or the terminal grid is drawn with.
type textPick struct {
	title string
	text  string
	mono  bool // terminal text keeps its columns
}

// pickTextByLongPress says a long press opens the selection sheet instead of selecting in
// place. On Android the chat's texts are drawn by NSGo, whose in-place selection did not
// start for people holding a message, so the sheet's text field does the selecting there;
// elsewhere a pointer still drags a selection over the chat as before.
var pickTextByLongPress = runtime.GOOS == "android"

// chatSelectable is the in-place selection the chat's texts allow.
func chatSelectable() core.Selectable {
	if pickTextByLongPress {
		return core.SelectableOff
	}
	return core.SelectableOn
}

// openTextPick shows text in the selection sheet; blank text opens nothing.
func (a *App) openTextPick(cx *core.Scope, title, text string, mono bool) {
	text = strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), " \n\t")
	if strings.TrimSpace(text) == "" || a.textPick == nil {
		return
	}
	playSelectionHaptic(cx)
	a.textPick.Set(textPick{title: title, text: text, mono: mono})
}

func textPickSheet(cx *core.Scope, a *App) base.Sheet {
	p := a.textPick.GetUntracked()
	closeFn := func() { a.textPick.Set(textPick{}) }
	hint := core.Text{
		Content:    tr().SessionPickHint(),
		Selectable: core.SelectableOff,
		StyleFunc: func() core.Style {
			return core.Style{Color: a.paletteOf(cx).TextMuted, FontSize: Tokens.FontCaption}
		},
	}
	field := core.Input{
		TestID:    "text-pick-field",
		Value:     func() string { return p.text },
		Readonly:  true,
		Multiline: true,
		HideCaret: true,
		StyleFunc: func() core.Style {
			pal := a.paletteOf(cx)
			st := core.Style{
				MinHeight:      core.Pt(96),
				MaxHeight:      core.Pt(440),
				Color:          pal.Text,
				SelectionColor: pal.AccentSoft,
				Background:     pal.SurfaceRaised,
				BorderWidth:    1,
				BorderColor:    pal.Border,
				CornerRadius:   12,
				Padding:        core.Symmetric(core.Points(10), core.Points(12)),
				FontSize:       a.BodyFontSize(),
				LineHeight:     a.BodyFontSize() + 7,
				FontFamily:     a.BodyFontFamily(),
			}
			if p.mono {
				st.FontFamily = core.FontMonospace
				st.FontSize = Tokens.FontMonoMeta
				st.LineHeight = Tokens.FontMonoMeta + 5
			}
			return st
		},
	}
	copyAll := ActionButton(cx, a, "text-pick-copy-all", tr().SessionCopyAll(), ActionPrimary, func() {
		if cx != nil {
			cx.SetClipboard(p.text)
		}
		a.notifyToastWithKind(tr().CommonCopied(), toastSuccess)
		closeFn()
	})
	return SheetModalFixed(cx, a, "text-pick-sheet", p.title, "text-pick-close", closeFn,
		[]core.Node{core.View{Style: core.Style{Gap: core.Points(10)}, Children: []core.Node{hint, field}}},
		nil,
		[]core.Node{copyAll})
}

// vtPickSpan is how many terminal lines around a long press the selection sheet shows.
const vtPickSpan = 60

// vtPickText is the terminal's text around drawn line lineIdx (0 the first line the canvas
// draws), as the person sees it: up to vtPickSpan lines on either side, with a TUI's
// scrollbar column taken off.
func vtPickText(s *VTScreen, lineIdx int) string {
	all := s.AllLines()
	if len(all) == 0 {
		return ""
	}
	rendered := min(len(all), maxVTCanvasRenderLines)
	at := len(all) - rendered + max(0, min(lineIdx, rendered-1))
	from, to := max(0, at-vtPickSpan), min(len(all), at+vtPickSpan+1)
	lines := make([]string, 0, to-from)
	for _, r := range all[from:to] {
		lines = append(lines, rowToString(r))
	}
	return strings.Trim(StripHerdrScrollbar(strings.Join(lines, "\n")), "\n")
}
