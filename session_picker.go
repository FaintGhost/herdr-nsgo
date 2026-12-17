package main

import (
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

// SessionPickerCard asks which of several sessions in the pane's folder is this pane's own, when
// nothing on the machine says so. A pick is remembered for the pane; the terminal stays one tap away.
func SessionPickerCard(cx *core.Scope, a *App, name string, choices []SessionChoice, onPick func(SessionChoice), onTerminal func()) core.Node {
	pal := func() Palette { return a.paletteOf(cx) }
	kids := []core.Node{
		core.Text{
			Content: tr().SessionPickTitle(name),
			StyleFunc: func() core.Style {
				return core.Style{Color: pal().Text, FontSize: Tokens.FontRowTitle, FontWeight: core.FontWeightMedium}
			},
		},
		core.Text{
			Content: tr().SessionPickBody(name),
			StyleFunc: func() core.Style {
				return core.Style{Color: pal().TextSecondary, FontSize: Tokens.FontCaption}
			},
		},
	}
	now := time.Now()
	var rows []core.Node
	for i, c := range choices {
		if i > 0 {
			rows = append(rows, InsetDivider(cx, a, Tokens.Space3))
		}
		choice := c
		label := choice.Label
		if label == "" {
			label = "…"
		}
		rows = append(rows, SheetListRow(cx, a, "session-pick-"+strconv.Itoa(i), label, chatTimeLabel(choice.Written, now), nil, false, true, func() {
			onPick(choice)
		}))
	}
	kids = append(kids, GroupCard(cx, a, "session-pick-list", rows))
	if onTerminal != nil {
		kids = append(kids, ActionButton(cx, a, "session-pick-terminal", tr().SessionSwitchToTerminal(), ActionSecondary, onTerminal))
	}
	return core.View{
		TestID: "session-picker",
		StyleFunc: func() core.Style {
			p := pal()
			bw := core.Points(0)
			if p.Dark {
				bw = 1
			}
			return core.Style{
				Background:   p.Surface,
				CornerRadius: Tokens.RadiusCard,
				BorderWidth:  bw,
				BorderColor:  p.Border,
				Padding:      core.All(Tokens.Space4),
				Gap:          Tokens.Space2,
			}
		},
		Children: kids,
	}
}
