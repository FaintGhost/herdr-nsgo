package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/chat"
)

func attachmentStrip(a *App, key TermKey) core.Node {
	draft := a.chatImages.Get()[key]
	var children []core.Node
	if draft.sending {
		children = append(children, ui.Spinner{Size: 16, Label: tr().SessionSendingAttachments()})
	}
	for i, file := range draft.files {
		chip := chat.Attachment{Label: file.name}
		if !file.document {
			chip.Image = core.ImageSource{Data: file.data}
		}
		if !draft.sending {
			chip.RemoveLabel = tr().SessionRemoveAttachment()
			if len(draft.files) > 1 {
				chip.RemoveLabel = tr().SessionRemoveAttachmentN(i+1, file.name)
			}
			chip.OnRemove = func() { a.removeChatAttachment(key, i) }
		}
		if len(draft.files) > 1 {
			children = append(children, core.View{Style: core.Style{MaxWidth: core.Pt(132), FlexShrink: core.NoShrink}, Children: []core.Node{chip}})
		} else {
			children = append(children, chip)
		}
	}
	var strip core.Ref
	return core.Scroll{
		TestID: "chat-image-attachment",
		Ref:    &strip, Horizontal: true, HideIndicator: true, NoShrink: true,
		Style: core.Style{Height: core.Pt(32)},
		OnLayout: func(core.Bounds) {
			if !draft.sending {
				strip.ScrollToEnd(false)
			}
		},
		Children: []core.Node{
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: Tokens.Space2}, Children: children},
		},
	}
}

// terminalSearchControls follows incoming output while the search is open.
func terminalSearchControls(cx *core.Scope, a *App, current func() *SessionTerminal) core.Node {
	count := core.NewMemo(cx, func() int {
		st := current()
		if st == nil {
			return 0
		}
		if st.rev != nil {
			_ = st.rev.Get()
		}
		return len(st.SearchMatches())
	}).Get
	return core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: Tokens.Space1},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string {
					n := count()
					st := current()
					if n == 0 || st == nil {
						return tr().SessionSearchNoMatch()
					}
					return fmt.Sprintf("%d/%d", min(st.searchIdx.Get()+1, n), n)
				},
				StyleFunc: func() core.Style {
					return core.Style{Color: a.paletteOf(cx).TextMuted, FontSize: Tokens.FontMonoMeta, FontFamily: core.FontMonospace}
				},
			},
			core.Show{
				When: func() bool { return count() > 1 },
				Then: func(cx *core.Scope) core.Node {
					return core.View{Style: core.Style{Direction: core.Row}, Children: []core.Node{
						IconTap(cx, a, "search-prev-btn", tr().SessionSearchPrev(), iconChevronU, func() {
							if st := current(); st != nil {
								st.PrevSearchMatch()
							}
						}),
						IconTap(cx, a, "search-next-btn", tr().SessionSearchNext(), iconChevronD, func() {
							if st := current(); st != nil {
								st.NextSearchMatch()
							}
						}),
					}}
				},
			},
		},
	}
}

// sessionScreen renders the unified Session view with seamless 0ms switching between
// Chat View (official NSGo ui/chat + ui/diff + Moshi Floating Glass Composer) and real 2D VT Terminal View:
//   - 44px compact safe-area header with 1-tap Quick Session Switcher, fixed 聊天|终端 segmented pill, search, tools
//   - Collapsible search bar (filters Chat cards in chat mode; jumps VT matches in vt mode)
//   - Active viewport (Chat View or VT Canvas, both kept mounted for <1ms visibility swap)
//   - Mode-adaptive bottom composer: Floating Liquid-Glass multiline composer in Chat mode (with >_ quick VT switch,
//     expandable tall editor, quote preview, and swipe-down keyboard dismiss) vs KeycapBar + terminal dock in VT mode.
func (u *uiController) sessionScreen(cx *core.Scope, showBack bool) core.Node {
	a := u.app
	searchOpen := core.NewSignal(cx, false)
	previewKey := core.NewSignal(cx, TermKey{})
	muxKey := core.NewSignal(cx, TermKey{})
	projectKey := core.NewSignal(cx, TermKey{})
	showAttachments := core.NewSignal(cx, false)
	var attachmentKey TermKey
	showVoice := core.NewSignal(cx, TermKey{})
	showSnippets := core.NewSignal(cx, false)
	showTools := core.NewSignal(cx, false)
	showSwitcher := core.NewSignal(cx, false)

	ctrlArmed := core.NewSignal(cx, false)
	ctrlLocked := core.NewSignal(cx, false)
	var lastCtrlTap time.Time

	composerExpanded := core.NewSignal(cx, true)
	composerTall := core.NewSignal(cx, false)
	composerInset := core.NewSignal(cx, core.Points(138))
	composerHeight := core.NewSignal(cx, core.Points(22))
	quotedText := core.NewSignal(cx, "")

	// Reset transient per-session UI state whenever the active session switches to a different terminal
	// (preserving quoted text / search / Ctrl state across seamless direct <-> relay route handoffs).
	lastSessionKey := u.activeSession.GetUntracked()
	cx.Effect(func() {
		next := u.activeSession.Get()
		if next != lastSessionKey {
			same := a.SameCanonicalSession(lastSessionKey, next)
			lastSessionKey = next
			if !same {
				quotedText.Set("")
				composerTall.Set(false)
				searchOpen.Set(false)
				ctrlArmed.Set(false)
				ctrlLocked.Set(false)
			}
		}
	})

	curKey := func() TermKey { return u.activeSession.Get() }
	curTerm := func() AggregatedTerminal {
		t, _ := a.FindTerminal(curKey())
		return t
	}
	curST := func() *SessionTerminal { return u.activeTerm.Get() }
	curChat := func() *ChatSessionController { return u.activeChat.Get() }
	isChatMode := func() bool { return u.sessionMode.Get() == "chat" }
	// A switch between 聊天 and 终端 in the same session animates the view that comes in; opening a
	// session, or moving to another one, does not.
	modeAnim := newModeSwap(cx)
	modeStyle := modeAnim.style()
	modeSeen, modeSeenKey, modeSeenChat := false, TermKey{}, false
	cx.Effect(func() {
		k, chat := curKey(), isChatMode()
		if modeSeen && k == modeSeenKey && chat != modeSeenChat {
			modeAnim.play(cx, !chat)
		}
		modeSeen, modeSeenKey, modeSeenChat = true, k, chat
	})

	searchChat := func() *ChatSessionController {
		if sc := u.subagentChat.Get(); sc != nil {
			return sc.ctrl
		}
		if isChatMode() {
			return curChat()
		}
		return nil
	}
	// A resize can remount the screen while the controllers retain their queries.
	hasChatQuery := func(ch *ChatSessionController) bool {
		return ch != nil && ch.searchQuery != nil && ch.searchQuery.Get() != ""
	}
	searchVisible := func() bool {
		if searchOpen.Get() || hasChatQuery(curChat()) || hasChatQuery(searchChat()) {
			return true
		}
		st := curST()
		return st != nil && st.searchQuery != nil && st.searchQuery.Get() != ""
	}
	toggleSearch := func() {
		animateSpringLayout(cx)
		if !searchVisible() {
			searchOpen.Set(true)
			return
		}
		searchOpen.Set(false)
		if ch := curChat(); hasChatQuery(ch) {
			ch.searchQuery.Set("")
		}
		if sc := u.subagentChat.Get(); sc != nil && hasChatQuery(sc.ctrl) {
			sc.ctrl.searchQuery.Set("")
		}
		if st := curST(); st != nil && st.searchQuery != nil && st.searchQuery.Get() != "" {
			st.SetSearch("")
		}
	}

	isCtrlActive := func() bool { return ctrlArmed.Get() || ctrlLocked.Get() }

	sendKeyOrBytes := func(logicalKey string, rawBytes []byte) {
		st := curST()
		if st != nil && st.Attached() {
			_ = st.SendInput(rawBytes, a.vtFontSize.Get())
			return
		}
		a.PressTo(curKey(), logicalKey)
	}

	buildFinalSendText := func(raw string) string {
		q := strings.TrimSpace(quotedText.Get())
		if q == "" {
			return raw
		}
		var qb strings.Builder
		for _, ln := range strings.Split(singleLineClip(q, 220), "\n") {
			qb.WriteString("> ")
			qb.WriteString(ln)
			qb.WriteByte('\n')
		}
		qb.WriteByte('\n')
		qb.WriteString(raw)
		return qb.String()
	}

	modeFor := func(kind string, term hc.Terminal) chatSubmitMode {
		// Wait/Steer queue semantics only apply while the Agent is actively busy ("working").
		// When the Agent is idle or done, send normally without showing "等待中" / "插队".
		if term.StateWord() != "working" {
			return chatNormal
		}
		return a.EffectiveSendMode(kind)
	}
	// justSent holds the Send button for its fly-off before a working agent's Stop takes its place,
	// so the tap answers under the finger; sendFlights counts sends to start each flight.
	justSent := core.NewSignal(cx, false)
	sendFlights := core.NewSignal(cx, 0)
	var sentGen int
	markSent := func() {
		sentGen++
		gen := sentGen
		justSent.Set(true)
		sendFlights.Set(sendFlights.GetUntracked() + 1)
		time.AfterFunc(sendHold, func() {
			a.post(func() {
				if gen == sentGen {
					justSent.Set(false)
				}
			})
		})
	}
	// A controlled input defers Value changes during an IME composition. Retire
	// that native edit session when sending so its eventual commit cannot append
	// the previous draft to the next message. Ordinary sends keep the same field.
	var composerRef core.Ref
	var composing, refocus bool
	editorGeneration := core.NewSignal(cx, 0)
	clearComposer := func(key TermKey) {
		a.SetCompose(key.String(), "")
		if composing && !cx.Disposed() && curKey() == key {
			refocus = composerRef.HoldsFocus()
			editorGeneration.Set(editorGeneration.GetUntracked() + 1)
		}
	}
	var vtSendGuard terminalSendGuard
	sendComposerText := func() {
		k := curKey()
		term := curTerm().Terminal
		kind := DetectHarnessKind(term)
		mode := modeFor(kind, term)
		draft := a.Compose(k.String())
		clearIfUnchanged := func() {
			if a.Compose(k.String()) == draft {
				clearComposer(k)
			}
		}
		raw := strings.TrimSpace(draft)
		if strings.HasPrefix(raw, "/") {
			mode = chatNormal
		}
		if isChatMode() && a.chatSendInFlight(k) {
			// The previous message is still on its way: keep this draft rather than race it in.
			a.notifyToastWithKind(errChatSendInFlight.Error(), toastWarn)
			return
		}
		if isChatMode() && len(a.chatImages.Get()[k].files) > 0 {
			chatCtrl := curChat()
			quote := quotedText.Get()
			before := chatCtrl.sendBoundary()
			playSelectionHaptic(cx)
			if a.clientForKey(k) != nil {
				markSent() // offline, the send fails at once and keeps the draft: nothing flies off
			}
			a.sendChatImage(k, buildFinalSendText(raw), kind, mode, func(message string, imageCount int) {
				clearIfUnchanged()
				if curKey() == k && quotedText.Get() == quote {
					quotedText.Set("")
				}
				if chatCtrl != nil && !chatCtrl.isClosed() {
					id := chatCtrl.recordAttachment(before, message, imageCount, string(mode))
					chatCtrl.confirmSubmission(id)
					chatCtrl.RefreshAsync()
				}
			})
			return
		}
		if raw == "" {
			return
		}
		text := buildFinalSendText(raw)
		quotedText.Set("")
		composerTall.Set(false)

		// In Chat View, ALWAYS route through RPC terminal.send so the background
		// SessionTerminal stays in observe=true and never shrinks a 140-col desktop PTY!
		if isChatMode() {
			chatCtrl := curChat()
			var optID string
			if chatCtrl != nil {
				optID = chatCtrl.beginChatSend(text, string(mode))
			}
			clearComposer(k)
			playSelectionHaptic(cx)
			markSent()
			// If a test injected a fake TranscriptBackend without a live RPC client, keep the optimistic turn cleanly.
			if a.clientForKey(k) == nil && a.transcriptBackend != nil {
				return
			}
			a.sendChatWithMode(k, text, kind, mode, func(err error) {
				if err != nil {
					if chatCtrl != nil {
						chatCtrl.RemoveOptimistic(optID)
					}
					a.post(func() {
						if strings.TrimSpace(a.Compose(k.String())) == "" {
							a.setCompose(k.String(), raw)
						}
					})
					return
				}
				if chatCtrl != nil {
					chatCtrl.confirmSubmission(optID)
					chatCtrl.RefreshAsync()
				}
			})
			return
		}
		// Several lines would each run as a command: ask for a second press first.
		if !vtSendGuard.allow(text, time.Now().UnixMilli()) {
			playSelectionHaptic(cx)
			a.notifyToastWithKind(vtSendGuard.notice(text), toastWarn)
			return
		}
		st := curST()
		// An agent's editor takes a line and its Enter typed in one burst as a paste, so the
		// Enter lands in the draft (Codex does this). hc's send types the line and then presses
		// Enter on its own, as the chat does, so agents go that way.
		if st != nil && st.Attached() && kind == "" {
			if err := st.SendInput([]byte(text+"\r"), a.vtFontSize.Get()); err == nil {
				clearComposer(k)
				return
			}
		}
		a.SendToWithCallback(k, text, func(err error) {
			if err == nil {
				a.post(clearIfUnchanged)
			}
		})
	}

	keycaps := []KeycapItem{
		{TestID: "keycap-esc", Label: "Esc", OnPress: func() { sendKeyOrBytes("esc", []byte{0x1b}) }},
		{TestID: "keycap-tab", Label: "Tab", OnPress: func() { sendKeyOrBytes("tab", []byte{'\t'}) }},
		{
			TestID: "keycap-ctrl",
			LabelFunc: func() string {
				if ctrlLocked.Get() {
					return "Ctrl🔒"
				}
				return "Ctrl"
			},
			Active: isCtrlActive,
			OnPress: func() {
				now := time.Now()
				if ctrlLocked.Get() {
					ctrlLocked.Set(false)
					ctrlArmed.Set(false)
					return
				}
				if ctrlArmed.Get() && now.Sub(lastCtrlTap) < 480*time.Millisecond {
					ctrlLocked.Set(true)
					ctrlArmed.Set(false)
					a.notifyToastWithKind(tr().SessionCtrlLocked(), toastInfo)
					return
				}
				ctrlArmed.Set(!ctrlArmed.Get())
				lastCtrlTap = now
			},
		},
		{TestID: "keycap-up", Label: "↑", OnPress: func() { sendKeyOrBytes("up", []byte("\x1b[A")) }},
		{TestID: "keycap-down", Label: "↓", OnPress: func() { sendKeyOrBytes("down", []byte("\x1b[B")) }},
		{TestID: "keycap-left", Label: "←", OnPress: func() { sendKeyOrBytes("left", []byte("\x1b[D")) }},
		{TestID: "keycap-right", Label: "→", OnPress: func() { sendKeyOrBytes("right", []byte("\x1b[C")) }},
		{TestID: "keycap-enter", Label: "↵", OnPress: func() { sendKeyOrBytes("enter", []byte{'\r'}) }},
		{
			TestID: "keycap-rightclick",
			Label:  tr().SessionRightClick(),
			Active: func() bool {
				st := curST()
				return st != nil && st.RightClickArmed()
			},
			OnPress: func() {
				st := curST()
				if st == nil {
					return
				}
				if st.ToggleRightClickArmed() {
					a.notifyToastWithKind(tr().SessionRightClickArmed(), toastSuccess)
				} else {
					a.notifyToastWithKind(tr().SessionRightClickDisarmed(), toastSuccess)
				}
			},
		},
		{TestID: "keycap-ctrlc", Label: "^C", Danger: true, OnPress: func() { sendKeyOrBytes("ctrl+c", []byte{0x03}) }},
		{TestID: "keycap-ctrld", Label: "^D", OnPress: func() { sendKeyOrBytes("ctrl+d", []byte{0x04}) }},
		{TestID: "keycap-ctrll", Label: "^L", OnPress: func() { sendKeyOrBytes("ctrl+l", []byte{0x0c}) }},
		{
			TestID: "keycap-composer",
			Label:  "⌨",
			Active: composerExpanded.Get,
			OnPress: func() {
				animateSpringLayout(cx)
				composerExpanded.Set(!composerExpanded.Get())
			},
		},
	}

	compactHeader := func() bool { return cx.Env().Window().Width < 376 }
	route := core.NewMemo(cx, func() routeLabel { return a.sessionRoute(curTerm()) }).Get
	var headerControls []core.Node
	if showBack {
		headerControls = append(headerControls, IconTap(cx, a, "session-back-btn", tr().CommonBack(), iconBack, u.closeSession))
	}
	headerControls = append(headerControls, base.Button{
		TestID: "session-switcher-btn",
		LabelFunc: func() string {
			r := route()
			return tr().SessionSwitcherLabel(curTerm().Terminal.Label(), r.where+r.status)
		},
		OnPress: func(core.PressEvent) { showSwitcher.Set(true) },
		Style: core.Style{
			FlexGrow:   1,
			FlexShrink: core.Shrink(1),
			MinWidth:   core.Pt(0),
			MinHeight:  core.Pt(Tokens.SizeTouch),
			Direction:  core.Row,
			AlignItems: core.AlignCenter,
			Gap:        Tokens.Space1,
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{FlexShrink: core.NoShrink, AlignItems: core.AlignCenter, Gap: Tokens.Space1},
				Children: []core.Node{
					HarnessBrandIcon(cx, a, func() hc.Terminal { return curTerm().Terminal }, "", 15),
					core.View{
						Style: core.Style{
							FlexShrink:     core.NoShrink,
							Width:          core.Pt(12),
							Height:         core.Pt(12),
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifyCenter,
						},
						Children: []core.Node{
							core.Show{
								// The header's fixed 12pt slot: the state dot, or a spinner while this chat syncs
								// or the app reconnects (which used to be a banner pushing the page down).
								When: func() bool {
									if active, _ := a.SyncStatus(); active {
										return true
									}
									ch := curChat()
									return isChatMode() && ch != nil && ch.IsActivelySyncing()
								},
								Then: func(cx *core.Scope) core.Node {
									return ui.Spinner{
										TestID: "session-header-sync-spinner",
										Size:   12,
										Label:  tr().SessionSyncing(),
									}
								},
								Else: func(cx *core.Scope) core.Node {
									return core.View{
										StyleFunc: func() core.Style {
											return withStateDot(core.Style{
												Width:        core.Pt(8),
												Height:       core.Pt(8),
												CornerRadius: 4,
											}, a.paletteOf(cx), curTerm().Terminal.StateWord())
										},
									}
								},
							},
						},
					},
				},
			},
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Overflow: core.Hidden, JustifyContent: core.JustifyCenter},
				Children: []core.Node{
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: Tokens.Space1},
						Children: []core.Node{
							core.Text{
								TestID:      "session-header-title",
								ContentFunc: func() string { return curTerm().Terminal.Label() },
								MaxLines:    1,
								Style:       core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), FontSize: Tokens.FontSession, FontWeight: core.FontWeightSemibold},
								StyleFunc:   ui.Colored(func() core.Color { return a.paletteOf(cx).Text }),
							},
							ui.Icon(lucide.ChevronDown, 13, func() core.Color { return a.paletteOf(cx).TextMuted }),
						},
					},
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter},
						Children: []core.Node{
							core.Text{
								TestID:      "session-route-tag",
								ContentFunc: func() string { return route().where },
								MaxLines:    1,
								Style:       core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), FontSize: Tokens.FontSection},
								StyleFunc:   ui.Colored(func() core.Color { return a.paletteOf(cx).TextMuted }),
							},
							core.Text{
								TestID:      "session-route-latency",
								ContentFunc: func() string { return route().status },
								MaxLines:    1,
								Style:       core.Style{FlexShrink: core.NoShrink, FontSize: Tokens.FontSection},
								StyleFunc:   ui.Colored(func() core.Color { return a.paletteOf(cx).TextMuted }),
							},
						},
					},
				},
			},
		},
	})

	modeSegmentPill := core.View{
		StyleFunc: func() core.Style {
			pal := a.paletteOf(cx)
			bw := core.Points(0)
			if pal.Dark {
				bw = 1
			}
			return core.Style{
				FlexShrink:   core.NoShrink,
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Background:   pal.SurfaceRaised,
				CornerRadius: Tokens.RadiusPill,
				BorderWidth:  bw,
				BorderColor:  pal.Border,
				Padding:      core.All(core.Points(3)),
				Gap:          core.Points(2),
			}
		},
		Children: []core.Node{
			sessionModeSegmentBtn(cx, a, "session-mode-chat", tr().SessionModeChat(), isChatMode, func() {
				u.setSessionMode("chat")
			}),
			sessionModeSegmentBtn(cx, a, "session-mode-vt", tr().SessionModeTerminal(), func() bool { return !isChatMode() }, func() {
				u.setSessionMode("vt")
			}),
		},
	}

	// Shared single-instance input editor (`id:session-composer`) used in both Floating Chat Glass Card and VT Dock
	// so there is never a duplicate TestID while switching modes in <1ms!
	composerEditor := core.Dynamic(func(cx *core.Scope) core.Node {
		_ = editorGeneration.Get()
		composing = false
		focus := refocus
		refocus = false
		return base.Input{
			Ref:                 &composerRef,
			AutoFocus:           focus,
			OnCompositionChange: func(c core.Composition) { composing = c.Composing },
			TestID:              "session-composer",
			Label:               tr().SessionComposerLabel(),
			Placeholder:         tr().SessionComposerPlaceholder(),
			Multiline:           true,
			SubmitBehavior:      core.SubmitBehaviorSubmit,
			Value: func() string {
				return a.Compose(curKey().String())
			},
			OnChange: func(txt string) {
				if !isChatMode() && isCtrlActive() && len(txt) == 1 {
					ch := strings.ToLower(txt)[0]
					if ch >= 'a' && ch <= 'z' {
						if !ctrlLocked.Get() {
							ctrlArmed.Set(false)
						}
						sendKeyOrBytes("ctrl+"+string(ch), []byte{ch - 'a' + 1})
						return
					}
				}
				a.SetCompose(curKey().String(), txt)
			},
			OnPaste: func(ev core.PasteEvent) {
				if !isChatMode() {
					return
				}
				for _, file := range ev.Files {
					if strings.HasPrefix(file.MIME, "image/") {
						a.attachChatImage(curKey(), file.Name, file.MIME, file.Data)
					}
				}
			},
			OnSubmit: func(string) {
				sendComposerText()
			},
			OnContentSizeChange: func(sz core.Size) {
				composerHeight.Set(sz.Height)
			},
			Style: core.Style{
				MinWidth:          core.Pt(0),
				MaxWidth:          core.Pct(100),
				AlignSelf:         core.AlignStretch,
				Overflow:          core.Hidden,
				FontSize:          Tokens.FontBody,
				LineHeight:        core.Points(20),
				TextAlignVertical: core.TextAlignVerticalTop,
			},
			StyleFunc: func() core.Style {
				pal := a.paletteOf(cx)
				if !isChatMode() {
					return core.Style{
						MinHeight:        core.Pt(Tokens.SizeTouch),
						MaxHeight:        core.Pt(64),
						Padding:          core.Symmetric(core.Points(9), Tokens.Space3),
						Background:       pal.SurfaceRaised,
						Color:            pal.Text,
						PlaceholderColor: pal.TextMuted,
						CaretColor:       pal.Accent,
						CornerRadius:     Tokens.RadiusCtrl,
						BorderColor:      pal.Border,
						BorderWidth:      1,
					}
				}
				maxLinesH := core.Points(112)
				minH := core.Points(34)
				if composerTall.Get() {
					maxLinesH = 220
					minH = 148
				}
				// Reserve the header, composer controls and safe area while the IME is open.
				available := cx.Env().Window().Height - cx.Env().KeyboardHeight() - cx.Env().SafeArea().Top - cx.Env().SafeArea().Bottom
				maxLinesH = min(maxLinesH, max(36, available-150))
				minH = min(minH, maxLinesH)
				curH := min(maxLinesH, max(minH, composerHeight.Get()+14))
				return core.Style{
					Height:           core.Pt(curH),
					MinHeight:        core.Pt(minH),
					Padding:          core.Symmetric(core.Points(7), core.Points(4)),
					Background:       core.Transparent,
					Color:            pal.Text,
					PlaceholderColor: pal.TextMuted,
					CaretColor:       pal.Accent,
				}
			},
		}
	})

	pickPhoto := func(key TermKey, chatMode bool) {
		if cx == nil {
			return
		}
		cx.PickImages(core.PickOptions{Multiple: chatMode, MaxDimension: 2400}, func(files []core.PickedFile) {
			if len(files) == 0 {
				return
			}
			if chatMode {
				for _, f := range files {
					a.attachChatImage(key, f.Name, f.MIME, f.Data)
				}
				return
			}
			a.UploadFileTo(key, files[0].Name, files[0].Data)
		})
	}

	uploadAction := func() {
		key := curKey()
		if !isChatMode() {
			pickPhoto(key, false)
			return
		}
		attachmentKey = key
		cx.DismissKeyboard()
		showAttachments.Set(true)
	}
	selector := core.NewSignal(cx, "")
	var selectorKey TermKey
	openAgentSelector := func(effort bool) {
		selectorKey = curKey()
		cx.DismissKeyboard()
		if effort {
			selector.Set("effort")
		} else {
			selector.Set("model")
		}
	}
	sendOrInterruptNode := func(cx *core.Scope) core.Node {
		return core.Show{
			When: func() bool {
				return isChatMode() && !justSent.Get() && len(a.chatImages.Get()[curKey()].files) == 0 &&
					curTerm().Terminal.StateWord() == "working" &&
					strings.TrimSpace(a.Compose(curKey().String())) == ""
			},
			Then: func(cx *core.Scope) core.Node {
				var pop *core.AnimatedStyle
				if !ui.ReduceMotion(cx) {
					sc := core.NewAnimatedValue(cx, 0.6)
					cx.StartAnimation(core.Spring(sc, 1, MoshiPressSpring), nil)
					pop = &core.AnimatedStyle{Scale: sc}
				}
				return base.Button{
					TestID: "session-interrupt-btn",
					Label:  tr().SessionInterrupt(),
					OnPress: func(core.PressEvent) {
						playSelectionHaptic(cx)
						a.InterruptTo(curKey())
					},
					Style: core.Style{
						Width:          core.Pt(34),
						Height:         core.Pt(34),
						FlexShrink:     core.NoShrink,
						CornerRadius:   17,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						Animated:       pop,
					},
					StyleFunc: func() core.Style {
						return core.Style{Background: a.paletteOf(cx).Accent}
					},
					Children: []core.Node{
						ui.Icon(lucide.Square, 13, func() core.Color { return a.paletteOf(cx).AccentFg }),
					},
				}
			},
			Else: func(cx *core.Scope) core.Node {
				if !isChatMode() {
					return base.Button{
						TestID:  "session-send-btn",
						Label:   tr().SessionSend(),
						OnPress: func(core.PressEvent) { playSelectionHaptic(cx); sendComposerText() },
						Style: core.Style{
							Width:          core.Pt(34),
							Height:         core.Pt(34),
							FlexShrink:     core.NoShrink,
							CornerRadius:   17,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifyCenter,
						},
						StyleFunc: func() core.Style { return core.Style{Background: a.paletteOf(cx).Accent} },
						Children:  []core.Node{ui.Icon(lucide.ArrowUp, 17, func() core.Color { return a.paletteOf(cx).AccentFg })},
					}
				}
				empty := func() bool {
					return strings.TrimSpace(a.Compose(curKey().String())) == "" && len(a.chatImages.Get()[curKey()].files) == 0
				}
				fly := newSendFlight(cx, sendFlights)
				return base.Button{
					TestID:   "session-send-btn",
					Label:    tr().SessionSend(),
					Disabled: func() bool { return empty() && !justSent.Get() },
					OnPress:  func(core.PressEvent) { sendComposerText() },
					Style: core.Style{
						Width:          core.Pt(34),
						Height:         core.Pt(34),
						FlexShrink:     core.NoShrink,
						CornerRadius:   17,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
					},
					StyleFunc: func() core.Style {
						p := a.paletteOf(cx)
						if empty() && !justSent.Get() {
							return core.Style{Background: p.Fill}
						}
						return core.Style{Background: p.Accent}
					},
					Children: []core.Node{core.View{Style: core.Style{Animated: fly}, Children: []core.Node{ui.Icon(lucide.ArrowUp, 17, func() core.Color {
						p := a.paletteOf(cx)
						if empty() && !justSent.Get() {
							return p.TextMuted
						}
						return p.AccentFg
					})}}},
				}
			},
		}
	}

	latestTranscriptModel := func() string {
		ch := curChat()
		if ch == nil {
			return ""
		}
		if ch.rev != nil {
			_ = ch.rev.Get()
		}
		items := ch.Items()
		for i := len(items) - 1; i >= 0; i-- {
			if m, _ := splitModelAndEffort(items[i].Model); m != "" {
				return m
			}
		}
		return ""
	}
	latestTranscriptEffort := func() string {
		ch := curChat()
		if ch == nil {
			return ""
		}
		if ch.rev != nil {
			_ = ch.rev.Get()
		}
		items := ch.Items()
		for i := len(items) - 1; i >= 0; i-- {
			if e := strings.TrimSpace(items[i].Effort); e != "" {
				return e
			}
			if _, e := splitModelAndEffort(items[i].Model); e != "" {
				return e
			}
		}
		return ""
	}
	activeModelChipLabel := func() string {
		if a.catalogRev != nil {
			_ = a.catalogRev.Get()
		}
		k := curKey()
		live := latestTranscriptModel()
		kind := DetectHarnessKind(curTerm().Terminal)
		catDef := a.InstantCatalogFor(k.InstanceID, kind, "").DefaultModel
		if m := a.SessionModel(k); m != "" {
			// If the optimistic selection is a bare Claude family alias ("opus"/"sonnet"/"haiku")
			// and the live transcript or host catalog knows the exact version ("claude-opus-5-5"),
			// display the specific version ("Opus 5.5") instead of bare "Opus".
			lowM := strings.ToLower(strings.TrimSpace(m))
			if lowM == "opus" || lowM == "sonnet" || lowM == "haiku" || lowM == "default" {
				if live != "" && (lowM == "default" || strings.Contains(strings.ToLower(live), lowM)) {
					return ShortModelLabel(live)
				}
				if catDef != "" && (lowM == "default" || strings.Contains(strings.ToLower(catDef), lowM)) {
					return ShortModelLabel(catDef)
				}
			}
			return ShortModelLabel(m)
		}
		if live != "" {
			return ShortModelLabel(live)
		}
		if catDef != "" {
			return ShortModelLabel(catDef)
		}
		return tr().SessionModel()
	}
	activeEffortChipLabel := func() string {
		if a.catalogRev != nil {
			_ = a.catalogRev.Get()
		}
		k := curKey()
		if e := a.SessionEffort(k); e != "" {
			return formatEffortChipLabel(e)
		}
		if e := latestTranscriptEffort(); e != "" {
			return formatEffortChipLabel(e)
		}
		kind := DetectHarnessKind(curTerm().Terminal)
		if cat := a.InstantCatalogFor(k.InstanceID, kind, ""); cat.DefaultEffort != "" {
			return formatEffortChipLabel(cat.DefaultEffort)
		}
		if def := defaultEffortForKind(kind); def != "" {
			return formatEffortChipLabel(def)
		}
		return tr().SessionEffort()
	}
	// composerMetaStrip shows the model, effort and context use as small glass chips just above the
	// composer; swiping it up or down grows or shrinks the editor.
	composerMetaStrip := func(cx *core.Scope) core.Node {
		hasModels := func() bool { return supportsModelEffortPicker(DetectHarnessKind(curTerm().Terminal)) }
		usage := func() ContextUsage {
			if a.catalogRev != nil {
				_ = a.catalogRev.Get()
			}
			if ch := curChat(); ch != nil {
				return ch.ContextUsage()
			}
			return ContextUsage{}
		}
		hasContext := func() bool { return usage().Valid() }
		chipStyle := func() core.Style {
			pal := a.paletteOf(cx)
			return core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Height:       core.Pt(28),
				Padding:      core.Symmetric(core.Points(0), core.Points(8)),
				Gap:          core.Points(4),
				CornerRadius: 14,
				Background:   pal.GlassSurface,
				BorderWidth:  1,
				BorderColor:  pal.GlassBorder,
			}
		}
		chipText := func(text func() string, color func() core.Color) core.Node {
			return core.Text{MaxLines: 1, ContentFunc: text, StyleFunc: func() core.Style {
				return core.Style{FontSize: 12.5, Color: color()}
			}}
		}
		secondary := func() core.Color { return a.paletteOf(cx).TextSecondary }
		muted := func() core.Color { return a.paletteOf(cx).TextMuted }
		seg := func(testID, fallback string, label func() string, effort bool) core.Node {
			text := func() string {
				if l := strings.TrimSpace(label()); l != "" {
					return l
				}
				return fallback
			}
			return core.View{
				TestID:    testID,
				Role:      core.RoleButton,
				LabelFunc: func() string { return fallback + " " + text() },
				OnPress: func(core.PressEvent) {
					playSelectionHaptic(cx)
					openAgentSelector(effort)
				},
				Style:    core.Style{Height: core.Pt(28), JustifyContent: core.JustifyCenter, Padding: core.Symmetric(core.Points(0), core.Points(2))},
				Children: []core.Node{chipText(text, secondary)},
			}
		}
		contextTint := func() core.Color {
			pal := a.paletteOf(cx)
			switch ratio := usage().Ratio(); {
			case ratio >= 0.90:
				return pal.Danger
			case ratio >= 0.75:
				return pal.Warn
			default:
				return pal.Running
			}
		}
		return core.Show{When: func() bool { return hasModels() || hasContext() }, Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID:        "chat-composer-meta",
				PanActivation: core.PanActivation{ActiveOffsetY: 12, FailOffsetX: 16},
				OnPan: func(ev core.PanEvent) {
					if ev.Phase != core.GestureEnded {
						return
					}
					if ev.Translation.Y > 26 {
						if composerTall.Get() {
							animateSpringLayout(cx)
							composerTall.Set(false)
						} else if cx != nil {
							cx.DismissKeyboard()
						}
					} else if ev.Translation.Y < -32 && !composerTall.Get() {
						animateSpringLayout(cx)
						playSelectionHaptic(cx)
						composerTall.Set(true)
					}
				},
				Style: core.Style{
					Direction:  core.Row,
					AlignItems: core.AlignCenter,
					Gap:        core.Points(6),
					Width:      core.Pct(100),
					MaxWidth:   core.Pt(Tokens.ChatMaxWidth),
					Padding:    core.Edges{Left: 4, Right: 4, Bottom: 6},
				},
				Children: []core.Node{
					core.Show{When: hasModels, Then: func(cx *core.Scope) core.Node {
						return core.View{StyleFunc: chipStyle, Children: []core.Node{
							seg("chat-model-selector", tr().SessionModel(), activeModelChipLabel, false),
							chipText(func() string { return "·" }, muted),
							seg("chat-effort-selector", tr().SessionEffort(), activeEffortChipLabel, true),
							ui.Icon(lucide.ChevronDown, 12, muted),
						}}
					}},
					core.Show{When: hasContext, Then: func(cx *core.Scope) core.Node {
						return core.View{
							TestID:    "chat-context-chip",
							Role:      core.RoleButton,
							LabelFunc: func() string { return usage().DetailLabel() },
							OnPress: func(core.PressEvent) {
								playSelectionHaptic(cx)
								if lbl := usage().DetailLabel(); lbl != "" {
									a.notifyToastWithKind(lbl, toastInfo)
								}
							},
							StyleFunc: chipStyle,
							Children: []core.Node{chipText(func() string {
								return tr().SessionContextPercent(int(usage().Percent() + 0.5))
							}, contextTint)},
						}
					}},
				},
			}
		}}
	}

	mountKey := u.activeSession.GetUntracked()
	u.sessionMountKey = mountKey
	var contentFade *core.AnimatedStyle
	if u.openedFromRow {
		u.openedFromRow = false
		op := core.NewAnimatedValue(cx, 0)
		cx.StartAnimation(core.Sequence(
			core.Delay(motionContentDelay),
			core.Timing(op, 1, core.TimingConfig{Duration: motionContentFade, Easing: chatEaseOut}),
		), nil)
		contentFade = &core.AnimatedStyle{Opacity: op}
	}

	return core.View{
		TestID:  "screen-session",
		MatchID: sessionMatchID(mountKey),
		StyleFunc: func() core.Style {
			pal := a.paletteOf(cx)
			return core.Style{
				FlexGrow:   1,
				FlexShrink: core.Shrink(1),
				MinHeight:  core.Pt(0),
				Position:   core.Relative,
				Background: pal.Bg,
			}
		},
		Children: []core.Node{
			// Keep the controls fixed and let the route use the full width below the title.
			core.View{
				Style: core.Style{
					PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea},
					Borders:    core.Edges{Bottom: 1},
					Animated:   contentFade,
				},
				StyleFunc: func() core.Style {
					p := a.paletteOf(cx)
					inset := Tokens.Space2
					if compactHeader() {
						inset = Tokens.Space1
					}
					return core.Style{Background: p.Surface, BorderColor: p.Separator, Padding: core.Symmetric(Tokens.Space1, inset)}
				},
				Children: []core.Node{
					core.View{
						StyleFunc: func() core.Style {
							gap := Tokens.Space1
							if compactHeader() {
								gap /= 2
							}
							return core.Style{Gap: gap}
						},
						Style: core.Style{
							Direction:  core.Row,
							AlignItems: core.AlignCenter,
							MinHeight:  core.Pt(Tokens.SizeTopbar),
						},
						Children: append(headerControls,
							modeSegmentPill,
							IconTap(cx, a, "session-tools-btn", tr().SessionMoreTools(), iconMore, func() { showTools.Set(true) }),
						),
					},
				},
			},
			// Collapsible in-session search bar (mode-aware)
			core.Show{
				When: searchVisible,
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						StyleFunc: func() core.Style {
							pal := a.paletteOf(cx)
							return core.Style{
								Direction:   core.Row,
								AlignItems:  core.AlignCenter,
								Gap:         Tokens.Space1,
								Padding:     core.Symmetric(Tokens.Space2, Tokens.Space3),
								Background:  pal.Surface,
								Borders:     core.Edges{Bottom: 1},
								BorderColor: pal.Separator,
							}
						},
						Children: []core.Node{
							core.View{
								Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
								Children: []core.Node{
									ui.Input{
										TestID:      "session-search-input",
										Label:       tr().SessionSearchSession(),
										AutoFocus:   searchOpen.GetUntracked(),
										Placeholder: tr().SessionSearchSession(),
										Value: func() string {
											if ch := searchChat(); ch != nil && ch.searchQuery != nil {
												return ch.searchQuery.Get()
											}
											if st := curST(); !isChatMode() && st != nil && st.searchQuery != nil {
												return st.searchQuery.Get()
											}
											return ""
										},
										OnChange: func(q string) {
											if ch := searchChat(); ch != nil && ch.searchQuery != nil {
												ch.searchQuery.Set(q)
											} else if st := curST(); !isChatMode() && st != nil {
												st.SetSearch(q)
											}
										},
										StyleFunc: func() core.Style {
											pal := a.paletteOf(cx)
											return core.Style{
												Width:        core.Pct(100),
												MinHeight:    core.Pt(Tokens.SizeKey),
												Background:   pal.SurfaceRaised,
												Color:        pal.Text,
												CornerRadius: Tokens.RadiusKey,
												BorderColor:  pal.Border,
												BorderWidth:  1,
											}
										},
									},
								},
							},
							core.Show{
								When: func() bool {
									st := curST()
									return !isChatMode() && st != nil && st.searchQuery != nil && strings.TrimSpace(st.searchQuery.Get()) != ""
								},
								Then: func(cx *core.Scope) core.Node {
									return terminalSearchControls(cx, a, curST)
								},
							},
							IconTap(cx, a, "session-search-close", tr().SessionCloseSearch(), iconClose, toggleSearch),
						},
					}
				},
			},
			// Main session body: BOTH Chat View and Terminal View stay mounted AND laid out in memory
			// (Absolute full-bleed + VisibilityHidden), so toggling 聊天 <-> 终端 runs ZERO Yoga re-layout
			// and ZERO view remount — flipping native View visibility in <1ms!
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Position: core.Relative, Overflow: core.Hidden, Animated: contentFade},
				Children: []core.Node{
					// A subagent's chat, read-only, over the session's: it has no composer, and back returns.
					core.Each(
						func() []*subagentChat {
							if sc := u.subagentChat.Get(); sc != nil {
								return []*subagentChat{sc}
							}
							return nil
						},
						func(sc *subagentChat) *subagentChat { return sc },
						func(cx *core.Scope, sc func() *subagentChat, _ func() int) core.Node {
							// While the subagent works, Claude Code takes messages for it; after, the chat is read-only.
							running := func() (string, bool) { return subagentRunning(curTerm().Terminal, sc().id) }
							canMessage := func() bool { _, ok := running(); return ok }
							draft := core.NewSignal(cx, "")
							sending := core.NewSignal(cx, false)
							sendDraft := func() {
								text := strings.TrimSpace(draft.Get())
								if text == "" || sending.Get() {
									return
								}
								title, ok := running()
								if !ok {
									return
								}
								sending.Set(true)
								ctrl := sc().ctrl
								a.SendToSubagent(ctrl.Key(), nonEmpty(title, sc().title), text, func(err error) {
									sending.Set(false)
									if err == nil {
										draft.Set("")
										ctrl.RefreshAsync()
									}
								})
							}
							return core.View{
								TestID: "subagent-chat",
								StyleFunc: func() core.Style {
									return core.Style{
										Position:   core.Absolute,
										Top:        core.Pt(0),
										Right:      core.Pt(0),
										Bottom:     core.Pt(0),
										Left:       core.Pt(0),
										ZIndex:     10,
										Background: a.paletteOf(cx).Bg,
									}
								},
								Children: []core.Node{
									core.View{
										Style: core.Style{
											Direction:  core.Row,
											AlignItems: core.AlignCenter,
											Gap:        Tokens.Space2,
											Padding:    core.Symmetric(Tokens.Space1, Tokens.PagePadX),
										},
										Children: []core.Node{
											IconTap(cx, a, "subagent-chat-back", tr().SessionBackToSession(), iconBack, u.closeSubagent),
											core.Text{
												Content:  sc().title,
												MaxLines: 1,
												StyleFunc: func() core.Style {
													return core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Color: a.paletteOf(cx).Text, FontSize: core.Points(15), FontWeight: core.FontWeightSemibold}
												},
											},
											core.Text{
												ContentFunc: func() string {
													if canMessage() {
														return tr().SessionSubagent()
													}
													return tr().SessionSubagentReadOnly()
												},
												StyleFunc: func() core.Style {
													return core.Style{FlexShrink: core.NoShrink, Color: a.paletteOf(cx).TextMuted, FontSize: Tokens.FontCaption}
												},
											},
										},
									},
									core.View{
										Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
										Children: []core.Node{
											// Without the message bar, the end of the chat clears the phone's
											// navigation or gesture bar itself.
											RenderChatSessionWithCallbacks(cx, a, sc().ctrl, curTerm, nil, nil, nil, func() core.Points {
												if canMessage() {
													return 16
												}
												return 24 + cx.Env().SafeArea().Bottom
											}),
										},
									},
									core.Show{
										When: canMessage,
										Then: func(cx *core.Scope) core.Node {
											return subagentMessageBar(cx, a, draft, sending, sendDraft)
										},
									},
								},
							}
						},
					),
					// Layer 1: Chat View (uses DisplayNone when in VT mode so Android View.GONE never blocks VT touches,
					// and under a subagent's chat, whose reader must reach nothing of the session's)
					core.View{
						StyleFunc: func() core.Style {
							if !isChatMode() || u.subagentChat.Get() != nil {
								return core.Style{Display: core.DisplayNone}
							}
							return core.Style{
								Position:      core.Absolute,
								Top:           core.Pt(0),
								Right:         core.Pt(0),
								Bottom:        core.Pt(0),
								Left:          core.Pt(0),
								PointerEvents: core.PointerEventsAuto,
								ZIndex:        2,
								Animated:      modeStyle,
							}
						},
						Children: []core.Node{
							core.Each(
								func() []*ChatSessionController {
									ch := curChat()
									if ch == nil {
										return nil
									}
									return []*ChatSessionController{ch}
								},
								func(ch *ChatSessionController) *ChatSessionController { return ch },
								func(cx *core.Scope, item func() *ChatSessionController, _ func() int) core.Node {
									return RenderChatSessionWithCallbacks(
										cx,
										a,
										item(),
										curTerm,
										func() { u.setSessionMode("vt") },
										func(targetKey TermKey) { u.openSession(cx, targetKey) },
										func(replyText string) {
											quotedText.Set(replyText)
											a.notifyToastWithKind(tr().SessionQuotedToComposer(), toastSuccess)
										}, composerInset.Get,
									)
								},
							),
						},
					},
					// Layer 2: Terminal View + dedicated VT sub-bar (uses DisplayNone when in Chat mode so Android View.GONE never blocks Chat long-press text selection!)
					core.View{
						StyleFunc: func() core.Style {
							if isChatMode() {
								return core.Style{Display: core.DisplayNone}
							}
							return core.Style{
								Position:      core.Absolute,
								Top:           core.Pt(0),
								Right:         core.Pt(0),
								Bottom:        core.Pt(0),
								Left:          core.Pt(0),
								PointerEvents: core.PointerEventsAuto,
								ZIndex:        2,
								Animated:      modeStyle,
							}
						},
						Children: []core.Node{
							// Dedicated VT sub-status bar: shows PTY cols×rows + Observe/Fit toggle without touching TopHeader!
							core.View{
								StyleFunc: func() core.Style {
									pal := a.paletteOf(cx)
									return core.Style{
										Direction:      core.Row,
										AlignItems:     core.AlignCenter,
										JustifyContent: core.JustifySpaceBetween,
										Gap:            Tokens.Space2,
										Padding:        core.Symmetric(core.Points(5), Tokens.PagePadX),
										Background:     pal.Surface,
										Borders:        core.Edges{Bottom: 1},
										BorderColor:    pal.Separator,
									}
								},
								Children: []core.Node{
									core.Text{
										MaxLines: 1,
										ContentFunc: func() string {
											st := curST()
											cols, rows := 0, 0
											if st != nil {
												if st.rev != nil {
													st.rev.Get() // the grid's size changes with a fit or a resize, not with a signal of its own
												}
												cols, rows = st.Screen().Size()
											}
											if cols <= 0 {
												cols = curTerm().Terminal.Cols
												rows = curTerm().Terminal.Rows
											}
											addr := curKey().Addr
											if cols > 0 && rows > 0 {
												if addr != "" {
													return fmt.Sprintf("%s · %d×%d", addr, cols, rows)
												}
												return fmt.Sprintf("%d×%d", cols, rows)
											}
											return addr
										},
										StyleFunc: func() core.Style {
											pal := a.paletteOf(cx)
											return core.Style{
												FlexGrow:   1,
												FlexShrink: core.Shrink(1),
												MinWidth:   core.Pt(0),
												Color:      pal.TextMuted,
												FontSize:   Tokens.FontMonoMeta,
												FontFamily: core.FontMonospace,
											}
										},
									},
									FilterPill(cx, a, "session-fit-toggle", func() string {
										st := curST()
										if st == nil || (st.observeSig != nil && st.observeSig.Get()) || (st.observeSig == nil && st.Observe()) {
											return tr().SessionObserve()
										}
										return tr().SessionFitted()
									}, func() bool {
										st := curST()
										return st != nil && !st.Observe()
									}, nil, func() {
										st := curST()
										if st == nil {
											return
										}
										nextObserve := !st.Observe()
										st.SetObserve(nextObserve, a.vtFontSize.Get())
										if nextObserve {
											a.notifyToastWithKind(tr().SessionSwitchedToObserve(), toastSuccess)
										} else {
											a.notifyToastWithKind(tr().SessionFittedToWindow(), toastSuccess)
										}
									}),
								},
							},
							core.View{
								Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Position: core.Relative, Overflow: core.Hidden},
								Children: []core.Node{
									core.Each(
										func() []*SessionTerminal {
											st := curST()
											if st == nil {
												return nil
											}
											return []*SessionTerminal{st}
										},
										func(st *SessionTerminal) *SessionTerminal { return st },
										func(cx *core.Scope, item func() *SessionTerminal, _ func() int) core.Node {
											item().pickText = func(text string) { a.openTextPick(cx, tr().SessionTerminalText(), text, true) }
											return RenderSessionTerminalConfigured(
												cx,
												item(),
												func() Palette { return a.paletteOf(cx) },
												func() VTPalette { return a.vtPaletteOf(cx) },
												a.vtFontSize.Get,
												a.MonoFontFamily,
												func() bool { return !isChatMode() },
											)
										},
									),
									core.Show{
										When: func() bool { return curST() == nil },
										Then: func(cx *core.Scope) core.Node {
											return RenderSessionTerminal(
												cx,
												nil,
												func() Palette { return a.paletteOf(cx) },
												func() VTPalette { return a.vtPaletteOf(cx) },
												a.vtFontSize.Get,
											)
										},
									},
									core.Show{
										When: func() bool {
											st := curST()
											return st != nil && st.scrolledUp != nil && st.scrolledUp.Get()
										},
										Then: func(cx *core.Scope) core.Node {
											return core.View{
												Style: core.Style{
													Position: core.Absolute,
													Right:    core.Pt(14),
													Bottom:   core.Pt(14),
												},
												Children: []core.Node{
													ActionButton(cx, a, "vt-scroll-bottom-fab", tr().SessionScrollBottom(), ActionPrimary, func() {
														if st := curST(); st != nil {
															st.ScrollToBottom()
														}
													}),
												},
											}
										},
									},
								},
							},
						},
					},
					// Floating Quiet Studio Chat Composer: centered at ChatMaxWidth on wide screens, zero drag-handle clutter.
					core.View{
						PointerEvents: core.PointerEventsBoxNone,
						OnLayout: func(b core.Bounds) {
							if b.Size.Height > 0 {
								composerInset.Set(b.Size.Height + 16)
							}
						},
						StyleFunc: func() core.Style {
							if !isChatMode() || u.subagentChat.Get() != nil {
								return core.Style{Display: core.DisplayNone}
							}
							return core.Style{
								Position:   core.Absolute,
								Left:       core.Pt(12),
								Right:      core.Pt(12),
								Bottom:     core.Pt(8),
								AlignItems: core.AlignCenter,
								PaddingEnv: core.EnvEdges{Bottom: core.EnvKeyboard},
								ZIndex:     5,
							}
						},
						Children: []core.Node{
							core.Show{When: func() bool { return curTerm().Terminal.Finished() }, Then: func(cx *core.Scope) core.Node {
								return core.View{
									StyleFunc: func() core.Style {
										return core.Style{Width: core.Pct(100), MaxWidth: core.Pt(Tokens.ChatMaxWidth), CornerRadius: Tokens.RadiusCard, Borders: core.All(1), BorderColor: a.paletteOf(cx).Border}
									},
									Children: []core.Node{sessionEndedBar(cx, a, func() hc.Terminal { return curTerm().Terminal }, func() {
										a.RemoveTerminal(curKey())
										u.closeSession()
									})},
								}
							}},
							core.Show{When: func() bool { return !curTerm().Terminal.Finished() }, Then: func(cx *core.Scope) core.Node { return composerMetaStrip(cx) }},
							core.View{
								TestID: "chat-glass-composer",
								StyleFunc: func() core.Style {
									if curTerm().Terminal.Finished() {
										return core.Style{Display: core.DisplayNone}
									}
									pal := a.paletteOf(cx)
									safeBottom := core.Points(0)
									if cx.Env().KeyboardHeight() == 0 {
										safeBottom = max(0, cx.Env().SafeArea().Bottom-4)
									}
									return core.Style{
										Width:        core.Pct(100),
										MaxWidth:     core.Pt(Tokens.ChatMaxWidth),
										Background:   pal.GlassSurface,
										CornerRadius: core.Points(24),
										BorderWidth:  1,
										BorderColor:  pal.GlassBorder,
										Padding:      core.All(core.Points(6)),
										Margin:       core.Edges{Bottom: safeBottom},
										Gap:          core.Points(6),
									}
								},
								Children: []core.Node{
									// Optional Quoted Reply chip (commentOnSelection)
									core.Show{
										When: func() bool { return strings.TrimSpace(quotedText.Get()) != "" },
										Then: func(cx *core.Scope) core.Node {
											return core.View{
												TestID: "composer-quote-banner",
												StyleFunc: func() core.Style {
													pal := a.paletteOf(cx)
													return core.Style{
														Direction:    core.Row,
														AlignItems:   core.AlignCenter,
														Gap:          Tokens.Space2,
														Background:   pal.AccentSoft,
														CornerRadius: Tokens.RadiusKey,
														Borders:      core.Edges{Left: 3},
														BorderColor:  pal.Accent,
														Padding:      core.Symmetric(core.Points(4), core.Points(8)),
													}
												},
												Children: []core.Node{
													core.Text{
														MaxLines: 1,
														ContentFunc: func() string {
															return tr().SessionQuotePreview(singleLineClip(plainQuotePreview(quotedText.Get()), 64))
														},
														StyleFunc: func() core.Style {
															return core.Style{
																FlexGrow:   1,
																FlexShrink: core.Shrink(1),
																MinWidth:   core.Pt(0),
																Color:      a.paletteOf(cx).TextSecondary,
																FontSize:   Tokens.FontMonoMeta,
															}
														},
													},
													core.View{
														TestID: "composer-quote-clear",
														Role:   core.RoleButton,
														OnPress: func(core.PressEvent) {
															quotedText.Set("")
														},
														Style: core.Style{Padding: core.Symmetric(core.Points(2), core.Points(6))},
														Children: []core.Node{
															core.Icon{
																SVG: iconClose,
																StyleFunc: func() core.Style {
																	return core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: a.paletteOf(cx).TextMuted}
																},
															},
														},
													},
												},
											}
										},
									},
									core.Show{
										When: func() bool { return isChatMode() && len(a.chatImages.Get()[curKey()].files) > 0 },
										Then: func(cx *core.Scope) core.Node {
											return core.Dynamic(func(cx *core.Scope) core.Node { return attachmentStrip(a, curKey()) })
										},
									},
									slashCommandBar(cx, a, func() string { return a.Compose(curKey().String()) }, curTerm, curChat, func() bool { return isChatMode() && quotedText.Get() == "" }),
									core.Show{When: isChatMode, Then: func(cx *core.Scope) core.Node {
										// One row: attach, the editor, voice, send; buttons stay at the bottom as the draft grows.
										ghost := func(testID, label string, icon func() *core.SVG, size core.Points, onPress func()) core.Node {
											return base.Button{
												TestID:  testID,
												Label:   label,
												OnPress: func(core.PressEvent) { onPress() },
												Style: core.Style{
													Width:          core.Pt(32),
													Height:         core.Pt(34),
													FlexShrink:     core.NoShrink,
													AlignItems:     core.AlignCenter,
													JustifyContent: core.JustifyCenter,
												},
												Children: []core.Node{ui.Icon(icon, size, func() core.Color { return a.paletteOf(cx).TextSecondary })},
											}
										}
										return core.View{
											Style: core.Style{Direction: core.Row, AlignItems: core.AlignEnd, Gap: core.Points(2)},
											Children: []core.Node{
												ghost("session-upload-btn", tr().SessionMoreInput(), lucide.Plus, 18, uploadAction),
												core.View{
													Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
													Children: []core.Node{composerEditor},
												},
												ghost("composer-voice-btn", tr().SessionVoiceInput(), lucide.Mic, 16, func() {
													playSelectionHaptic(cx)
													showVoice.Set(curKey())
												}),
												sendOrInterruptNode(cx),
											},
										}
									}},
								},
							},
						},
					},
				},
			},
			// Terminal-mode bottom dock (KeycapBar + compact terminal composer; hidden in Chat mode!)
			core.View{
				StyleFunc: func() core.Style {
					if isChatMode() {
						return core.Style{Display: core.DisplayNone}
					}
					pal := a.paletteOf(cx)
					return core.Style{
						Display:    core.DisplayFlex,
						Background: pal.Surface,
						PaddingEnv: core.EnvEdges{Bottom: core.EnvKeyboard},
					}
				},
				Children: []core.Node{
					// A finished terminal takes no input: say so where the keys were, with the way out.
					core.Show{When: func() bool { return curTerm().Terminal.Finished() }, Then: func(cx *core.Scope) core.Node {
						return sessionEndedBar(cx, a, func() hc.Terminal { return curTerm().Terminal }, func() {
							a.RemoveTerminal(curKey())
							u.closeSession()
						})
					}},
					core.Show{When: func() bool {
						return !curTerm().Terminal.Finished() && hc.SupportedMux(curTerm().Terminal.Labels[hc.MuxKindLabel])
					}, Then: func(cx *core.Scope) core.Node {
						return KeycapBar(cx, a, append([]KeycapItem{{TestID: "keycap-mux", LabelFunc: func() string { return curTerm().Terminal.Labels[hc.MuxKindLabel] }, OnPress: func() { muxKey.Set(curKey()) }}}, keycaps...))
					}, Else: func(cx *core.Scope) core.Node {
						return core.Show{When: func() bool { return !curTerm().Terminal.Finished() }, Then: func(cx *core.Scope) core.Node { return KeycapBar(cx, a, keycaps) }}
					}},
					core.Show{
						When: func() bool { return !isChatMode() && composerExpanded.Get() && !curTerm().Terminal.Finished() },
						Then: func(cx *core.Scope) core.Node {
							return core.View{
								StyleFunc: func() core.Style {
									pal := a.paletteOf(cx)
									return core.Style{
										Direction:   core.Row,
										AlignItems:  core.AlignCenter,
										Gap:         Tokens.Space2,
										Padding:     core.Symmetric(Tokens.Space2, Tokens.Space3),
										PaddingEnv:  core.EnvEdges{Bottom: core.EnvSafeArea},
										Background:  pal.Surface,
										Borders:     core.Edges{Top: 1},
										BorderColor: pal.Separator,
									}
								},
								Children: []core.Node{
									IconButton(cx, a, "session-upload-btn", tr().SessionUploadImage(), iconImage, false, uploadAction),
									IconButton(cx, a, "session-snippets-btn", tr().SessionPhrases(), iconSnippets, false, func() {
										showSnippets.Set(true)
									}),
									core.View{
										Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
										Children: []core.Node{composerEditor},
									},
									sendOrInterruptNode(cx),
								},
							}
						},
					},
				},
			},
			core.Show{When: func() bool { return selector.Get() != "" && selectorKey == curKey() && isChatMode() }, Then: func(cx *core.Scope) core.Node {
				return mobileAgentPicker(cx, a, curTerm(), latestTranscriptModel(), selector.Get() == "effort", func() { selector.Set("") })
			}},
			// Quiet Studio Quick Session Switcher Sheet (grouped GroupCards: 需要你 -> 运行中 -> 空闲与在线)
			core.Presence{
				When: showSwitcher.Get,
				Then: func(cx *core.Scope) core.Node {
					all := a.aggTerms.Get()
					var waiting, working, idle []AggregatedTerminal
					for _, it := range all {
						if it.Terminal.Finished() {
							continue
						}
						switch {
						case it.Terminal.NeedsYou():
							waiting = append(waiting, it)
						case it.Terminal.StateWord() == "working":
							working = append(working, it)
						default:
							idle = append(idle, it)
						}
					}
					var body []core.Node
					appendGroup := func(title string, list []AggregatedTerminal) {
						if len(list) == 0 {
							return
						}
						tCopy := fmt.Sprintf("%s · %d", title, len(list))
						body = append(body, SectionHeader(cx, a, func() string { return tCopy }, nil))
						var rows []core.Node
						for i, entry := range list {
							if i > 0 {
								rows = append(rows, InsetDivider(cx, a, 34))
							}
							it := entry
							isCur := it.Key == curKey()
							rows = append(rows, core.View{
								TestID: "switcher-item-" + it.Key.String(),
								Role:   core.RoleButton,
								OnPress: func(core.PressEvent) {
									playSelectionHaptic(cx)
									showSwitcher.Set(false)
									if it.Key != curKey() {
										u.openSession(cx, it.Key)
									}
								},
								StyleFunc: func() core.Style {
									pal := a.paletteOf(cx)
									bg := core.Transparent
									if isCur {
										bg = pal.AccentSoft
									}
									return core.Style{
										Direction:      core.Row,
										AlignItems:     core.AlignCenter,
										JustifyContent: core.JustifySpaceBetween,
										Gap:            Tokens.Space3,
										Background:     bg,
										Padding:        core.Symmetric(core.Points(11), core.Points(14)),
									}
								},
								Children: []core.Node{
									core.View{
										StyleFunc: func() core.Style {
											return withStateDot(core.Style{
												FlexShrink:   core.NoShrink,
												Width:        core.Pt(8),
												Height:       core.Pt(8),
												CornerRadius: 4,
											}, a.paletteOf(cx), it.Terminal.StateWord())
										},
									},
									core.View{
										Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: core.Points(2)},
										Children: []core.Node{
											core.Text{
												MaxLines: 1,
												Content:  it.Terminal.Label(),
												StyleFunc: func() core.Style {
													return core.Style{
														Color:      a.paletteOf(cx).Text,
														FontSize:   Tokens.FontRowTitle,
														FontWeight: core.FontWeightMedium,
													}
												},
											},
											core.Text{
												MaxLines: 1,
												Content:  fmt.Sprintf("%s · %s · %s", it.InstanceName, it.Key.Addr, shortPath(it.Terminal.CurrentDir())),
												StyleFunc: func() core.Style {
													return core.Style{
														Color:      a.paletteOf(cx).TextMuted,
														FontSize:   Tokens.FontMonoMeta,
														FontFamily: core.FontMonospace,
													}
												},
											},
										},
									},
									func() core.Node {
										if isCur {
											return core.Icon{
												SVG: iconCheck,
												StyleFunc: func() core.Style {
													return core.Style{Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.NoShrink, Color: a.paletteOf(cx).Text}
												},
											}
										}
										return StatusBadge(cx, a, func() string { return it.Terminal.StateWord() })
									}(),
								},
							})
						}
						body = append(body, GroupCard(cx, a, "", rows))
					}
					appendGroup(tr().SessionGroupNeedsYou(), waiting)
					appendGroup(tr().SessionGroupRunning(), working)
					appendGroup(tr().SessionGroupIdle(), idle)
					if len(body) == 0 {
						body = append(body, EmptyStateCard(cx, a, tr().SessionSwitcherEmptyTitle(), tr().SessionSwitcherEmptyBody(), "", "", nil))
					}
					return SheetModal(cx, a, "sheet-session-switcher", tr().SessionSwitcherTitle(), "sheet-session-switcher-close", func() {
						showSwitcher.Set(false)
					}, body)
				},
			},
			core.Presence{When: func() bool { return showAttachments.Get() && attachmentKey == curKey() && isChatMode() }, Then: func(sheet *core.Scope) core.Node {
				key := attachmentKey
				close := func() { showAttachments.Set(false) }
				expandLabel := tr().SessionExpandEditor()
				if composerTall.Get() {
					expandLabel = tr().SessionCollapseEditor()
				}
				return SheetModal(sheet, a, "sheet-attachments", tr().SessionInputTools(), "attachments-close", close, []core.Node{
					GroupCard(sheet, a, "", []core.Node{
						SheetListRow(sheet, a, "attachment-photo", tr().SessionPhotoLibrary(), "", lucide.Images(), false, false, func() { close(); pickPhoto(key, true) }),
						InsetDivider(sheet, a, 46),
						SheetListRow(sheet, a, "attachment-camera", tr().SessionTakePhoto(), "", lucide.Camera(), false, false, func() {
							close()
							cx.TakePhoto(core.PhotoOptions{MaxDimension: 2400}, func(f *core.PickedFile, err error) {
								if err != nil {
									a.notifyToastWithKind(tr().SessionCameraFailed(err.Error()), toastError)
									return
								}
								if f != nil {
									a.attachChatImage(key, f.Name, f.MIME, f.Data)
								}
							})
						}),
						InsetDivider(sheet, a, 46),
						SheetListRow(sheet, a, "attachment-clipboard", tr().SessionClipboardImage(), "", lucide.Clipboard(), false, false, func() {
							close()
							cx.ReadClipboardImage(func(im core.ClipboardImage, ok bool, err error) {
								if err != nil {
									a.notifyToastWithKind(err.Error(), toastError)
									return
								}
								if !ok {
									a.notifyToastWithKind(tr().SessionClipboardNoImage(), toastWarn)
									return
								}
								a.attachChatImage(key, "clipboard.png", "image/png", im.PNG)
							})
						}),
						InsetDivider(sheet, a, 46),
						SheetListRow(sheet, a, "attachment-document", tr().SessionChooseFile(), "", lucide.File(), false, false, func() {
							close()
							cx.PickFiles(core.PickFilesOptions{}, func(files []core.File, err error) {
								if err != nil {
									a.notifyToastWithKind(err.Error(), toastError)
									return
								}
								if len(files) == 0 {
									return
								}
								f := files[0]
								go func() {
									data, err := readPickedAttachment(f)
									a.post(func() {
										if err != nil {
											a.notifyToastWithKind(err.Error(), toastError)
											return
										}
										a.attachChatImage(key, f.Name, f.MIME, data)
									})
								}()
							})
						}),
					}),
					GroupCard(sheet, a, "", []core.Node{
						SheetListRow(sheet, a, "session-snippets-btn", tr().SessionVoiceAndPhrases(), "", lucide.TextQuote(), false, true, func() { close(); showSnippets.Set(true) }),
						InsetDivider(sheet, a, 46),
						SheetListRow(sheet, a, "session-expand-composer-btn", expandLabel, "", lucide.Maximize2(), false, false, func() { close(); animateSpringLayout(cx); composerTall.Set(!composerTall.Get()) }),
					}),
				})
			}},
			core.Presence{When: func() bool { return showVoice.Get() != (TermKey{}) && showVoice.Get() == curKey() }, Then: func(cx *core.Scope) core.Node {
				return dictationSheet(cx, a, curKey(), func() { showVoice.Set(TermKey{}) })
			}},
			core.Presence{When: func() bool { return muxKey.Get() != (TermKey{}) && muxKey.Get() == curKey() && !isChatMode() }, Then: func(cx *core.Scope) core.Node {
				return muxControls(cx, a, curTerm().Terminal.Labels[hc.MuxKindLabel], curKey(), func() { muxKey.Set(TermKey{}) })
			}},
			// Snippets bottom sheet
			core.Presence{
				When: showSnippets.Get,
				Then: func(cx *core.Scope) core.Node {
					return SheetModal(cx, a, "sheet-snippets", tr().SessionVoiceAndPhrases(), "sheet-snippets-close", func() {
						showSnippets.Set(false)
					}, []core.Node{
						GroupCard(cx, a, "", []core.Node{
							SheetListRow(cx, a, "start-dictation", tr().SessionVoiceInput(), "", iconMic, false, true, func() { showSnippets.Set(false); showVoice.Set(curKey()) }),
						}),
						GroupCard(cx, a, "", []core.Node{
							core.Each(
								func() []Snippet {
									list := a.snippets.Get()
									if !isChatMode() {
										return list
									}
									var items []Snippet
									for _, v := range list {
										if !v.Binding {
											items = append(items, v)
										}
									}
									return items
								},
								func(s Snippet) string { return s.ID },
								func(cx *core.Scope, item func() Snippet, idx func() int) core.Node {
									sn0 := item()
									return core.View{
										Children: []core.Node{
											core.Show{
												When: func() bool { return idx() > 0 },
												Then: func(cx *core.Scope) core.Node { return InsetDivider(cx, a, 14) },
											},
											core.View{
												TestID: "snippet-item-" + sn0.ID,
												Role:   core.RoleButton,
												OnPress: func(core.PressEvent) {
													playSelectionHaptic(cx)
													sn := item()
													if sn.Binding {
														seq, err := terminalBinding(sn.Text)
														if err != nil {
															a.notifyToastWithKind(err.Error(), toastError)
															return
														}
														st := curST()
														if st == nil || !st.Attached() {
															a.notifyToastWithKind(tr().SessionTerminalNotAttached(), toastError)
															return
														}
														if err := st.SendInput(seq, a.vtFontSize.Get()); err != nil {
															a.notifyToastWithKind(err.Error(), toastError)
															return
														}
													} else {
														a.SetCompose(curKey().String(), sn.Text)
													}
													showSnippets.Set(false)
												},
												Style: core.Style{
													Padding: core.Symmetric(core.Points(11), core.Points(14)),
													Gap:     core.Points(2),
												},
												Children: []core.Node{
													core.Text{
														ContentFunc: func() string { return item().Label },
														StyleFunc: func() core.Style {
															pal := a.paletteOf(cx)
															return core.Style{Color: pal.Text, FontSize: Tokens.FontRowTitle, FontWeight: core.FontWeightMedium}
														},
													},
													core.Text{
														ContentFunc: func() string { return item().Text },
														StyleFunc: func() core.Style {
															pal := a.paletteOf(cx)
															return core.Style{Color: pal.TextMuted, FontSize: Tokens.FontMonoMeta, FontFamily: core.FontMonospace}
														},
													},
												},
											},
										},
									}
								},
							),
						}),
					})
				},
			},
			core.Presence{When: func() bool { return projectKey.Get() != (TermKey{}) && projectKey.Get() == curKey() }, Then: func(cx *core.Scope) core.Node {
				return projectSheet(cx, a, curTerm(), func() { projectKey.Set(TermKey{}) })
			}},
			core.Presence{When: func() bool { return previewKey.Get() != (TermKey{}) && previewKey.Get() == curKey() }, Then: func(cx *core.Scope) core.Node {
				return browserPreviewSheet(cx, a, curKey(), func() { previewKey.Set(TermKey{}) })
			}},
			// Quiet Studio Tools / Links / Lifecycle bottom sheet (GroupCard + SheetListRow, Search entry included)
			core.Presence{
				When: showTools.Get,
				Then: func(cx *core.Scope) core.Node {
					var links []string
					if st := curST(); st != nil {
						links = st.Screen().ExtractLinks()
					}
					primaryRows := []core.Node{
						SheetListRow(cx, a, "session-search-btn", tr().SessionSearchSession(), "", iconSearch, false, false, func() {
							showTools.Set(false)
							toggleSearch()
						}),
					}
					primaryRows = append(primaryRows, core.Show{
						When: func() bool {
							t := curTerm().Terminal
							return t.Address != "" && !t.Finished() && (t.Labels[desktopSpaceLabel] == "" || !t.Keep)
						},
						Then: func(cx *core.Scope) core.Node {
							return core.Group{InsetDivider(cx, a, 46), SheetListRow(cx, a, "tool-show-desktop", tr().SessionShowOnDesktop(), "", iconPanels, false, false, func() {
								target := curTerm()
								showTools.Set(false)
								a.showOnDesktop(target)
							})}
						},
					})
					if on, _ := hc.SplitMachineAddr(curKey().Addr); on == "" {
						primaryRows = append(primaryRows,
							InsetDivider(cx, a, 46),
							SheetListRow(cx, a, "tool-preview", tr().SessionPreviewHostPage(), "", iconGlobe, false, true, func() { showTools.Set(false); previewKey.Set(curKey()) }),
						)
					}
					primaryRows = append(primaryRows,
						InsetDivider(cx, a, 46),
						SheetListRow(cx, a, "tool-project", tr().SessionFilesAndDiff(), "", iconFolderGt, false, true, func() { showTools.Set(false); projectKey.Set(curKey()) }),
						InsetDivider(cx, a, 46),
						SheetListRow(cx, a, "tool-copy-text", tr().SessionCopyScreenText(), "", iconCopy, false, false, func() {
							if st := curST(); st != nil && cx != nil {
								clean := StripHerdrScrollbar(st.Screen().PlainText())
								cx.SetClipboard(clean)
								a.notifyToastWithKind(tr().SessionCopiedScreenText(), toastSuccess)
							}
							showTools.Set(false)
						}),
						InsetDivider(cx, a, 46),
						SheetListRow(cx, a, "tool-pick-file", tr().SessionUploadToWorkdir(), "", iconUpload, false, false, func() {
							showTools.Set(false)
							if cx == nil {
								return
							}
							cx.PickFiles(core.PickFilesOptions{}, func(files []core.File, err error) {
								if err != nil || len(files) == 0 {
									return
								}
								f := files[0]
								if f.Path == "" {
									a.notifyToastWithKind(tr().SessionFilePathUnreadable(), toastError)
									return
								}
								data, rerr := os.ReadFile(f.Path)
								if rerr != nil {
									a.notifyToastWithKind(tr().SessionReadFileFailed(rerr.Error()), toastError)
									return
								}
								a.UploadFileTo(curKey(), f.Name, data)
							})
						}),
					)
					// Lifecycle rows fit the terminal's state: a live one can be interrupted or ended,
					// a finished one removed. Ending a live terminal asks first, as it cannot be undone.
					var dangerRows []core.Node
					if cur := curTerm().Terminal; cur.Finished() {
						dangerRows = []core.Node{
							SheetListRow(cx, a, "tool-rm", tr().SessionRemoveEnded(), "", iconTrash, true, false, func() {
								a.RemoveTerminal(curKey())
								showTools.Set(false)
								u.closeSession()
							}),
						}
					} else {
						dangerRows = []core.Node{
							SheetListRow(cx, a, "tool-interrupt", tr().SessionInterruptCurrent(), "", iconStop, false, false, func() {
								a.InterruptTo(curKey())
								showTools.Set(false)
							}),
							InsetDivider(cx, a, 46),
							SheetListRow(cx, a, "tool-kill", tr().SessionKillTerminalMenu(), "", iconOctagonX, true, false, func() {
								key, name := curKey(), curTerm().Terminal.Label()
								showTools.Set(false)
								if cx == nil {
									return
								}
								cx.ShowAlert(core.AlertConfig{
									Title:   tr().SessionKillTitle(name),
									Message: tr().SessionKillMessage(),
									Actions: []core.AlertAction{
										{Label: tr().SessionKillTerminal(), Role: core.AlertDestructive},
										{Label: tr().CommonCancel(), Role: core.AlertCancel},
									},
									Cancelable: true,
								}, func(i int) {
									if i == 0 {
										a.KillTerminal(key)
									}
								})
							}),
						}
					}
					body := []core.Node{
						GroupCard(cx, a, "", primaryRows),
						GroupCard(cx, a, "", dangerRows),
					}
					if len(links) > 0 {
						body = append(body, SectionHeader(cx, a, func() string { return tr().SessionLinksAndPaths() }, nil))
						var linkRows []core.Node
						for i, l := range links {
							if i > 0 {
								linkRows = append(linkRows, InsetDivider(cx, a, 46))
							}
							link := l
							ic := iconLink
							if strings.HasPrefix(link, "http://") || strings.HasPrefix(link, "https://") {
								ic = iconExtLink
							}
							linkRows = append(linkRows, SheetListRow(cx, a, fmt.Sprintf("tool-link-%d", i), link, "", ic, false, false, func() {
								if strings.HasPrefix(link, "http://") || strings.HasPrefix(link, "https://") {
									if cx != nil {
										cx.OpenURL(link, nil)
									}
								} else if cx != nil {
									cx.SetClipboard(link)
									a.notifyToastWithKind(tr().SessionCopiedPath(link), toastSuccess)
								}
								showTools.Set(false)
							}))
						}
						body = append(body, GroupCard(cx, a, "", linkRows))
					}
					return SheetModal(cx, a, "sheet-session-tools", tr().SessionToolsTitle(), "sheet-session-tools-close", func() {
						showTools.Set(false)
					}, body)
				},
			},
		},
	}
}

func sessionModeSegmentBtn(cx *core.Scope, a *App, testID, label string, activeFn func() bool, onPress func()) core.Node {
	scale := newPressScale(cx)
	return core.View{
		TestID:      testID,
		Role:        core.RoleButton,
		OnPressDown: func(core.PressEvent) { pressSpringTo(cx, scale, 0.95) },
		OnPressUp:   func(core.PressEvent) { pressSpringTo(cx, scale, 1.0) },
		OnPress: func(core.PressEvent) {
			pressSpringTo(cx, scale, 1.0)
			if onPress != nil {
				onPress()
			}
		},
		Style: core.Style{Animated: pressAnimStyle(scale)},
		StyleFunc: func() core.Style {
			pal := a.paletteOf(cx)
			bg := core.Transparent
			if activeFn() {
				bg = pal.Surface
			}
			return core.Style{
				FlexShrink:     core.NoShrink,
				MinHeight:      core.Pt(26),
				MinWidth:       core.Pt(Tokens.SizeTouch),
				Padding:        core.Symmetric(core.Points(3), Tokens.Space2),
				CornerRadius:   Tokens.RadiusPill,
				Background:     bg,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				Transition:     motionSelect,
			}
		},
		Children: []core.Node{
			core.Text{
				Content: label,
				StyleFunc: func() core.Style {
					pal := a.paletteOf(cx)
					fg := pal.TextSecondary
					if activeFn() {
						fg = pal.Text
					}
					return core.Style{
						Color:      fg,
						FontSize:   Tokens.FontCaption,
						FontWeight: core.FontWeightMedium,
					}
				},
			},
		},
	}
}

// sendHold is how long Send stays after a tap: its arrow's wind-up and fly-off, and a beat.
var sendHold = 70*time.Millisecond + 240*time.Millisecond + 40*time.Millisecond

// newSendFlight animates the send arrow each time flights changes, after ui-moments' Paper Plane: it
// dips, flies up shrinking and fading, then springs back from below for the next message.
func newSendFlight(cx *core.Scope, flights *core.Signal[int]) *core.AnimatedStyle {
	if ui.ReduceMotion(cx) {
		return nil
	}
	y := core.NewAnimatedValue(cx, 0)
	op := core.NewAnimatedValue(cx, 1)
	sc := core.NewAnimatedValue(cx, 1)
	last := flights.GetUntracked()
	instant := core.TimingConfig{Duration: time.Millisecond}
	cx.Effect(func() {
		n := flights.Get()
		if n == last {
			return
		}
		last = n
		out := core.TimingConfig{Duration: 240 * time.Millisecond, Easing: chatEaseIn}
		cx.StartAnimation(core.Sequence(
			core.Timing(y, 2.5, core.TimingConfig{Duration: 70 * time.Millisecond, Easing: chatEaseOut}),
			core.Parallel(core.Timing(y, -20, out), core.Timing(op, 0, out), core.Timing(sc, 0.55, out)),
			core.Parallel(core.Timing(y, 12, instant), core.Timing(sc, 0.6, instant)),
			core.Delay(60*time.Millisecond),
			core.Parallel(
				core.Spring(y, 0, chatArriveSpring),
				core.Spring(sc, 1, chatArriveSpring),
				core.Timing(op, 1, core.TimingConfig{Duration: 200 * time.Millisecond, Easing: chatEaseOut}),
			),
		), nil)
	})
	return &core.AnimatedStyle{TranslateY: y, Opacity: op, Scale: sc}
}

// sessionEndedBar stands where the keys and composer were once the terminal has finished: what
// happened, and the one thing left to do with it.
func sessionEndedBar(cx *core.Scope, a *App, term func() hc.Terminal, onRemove func()) core.Node {
	detail := func() string {
		t := term()
		switch {
		case t.ExitCode != nil && *t.ExitCode == 0:
			return tr().SessionExitedOk()
		case t.ExitCode != nil:
			return tr().SessionExitedCode(strconv.Itoa(*t.ExitCode))
		default:
			return tr().SessionExitedEnded()
		}
	}
	return core.View{
		TestID: "session-ended-bar",
		StyleFunc: func() core.Style {
			pal := a.paletteOf(cx)
			return core.Style{
				Direction:   core.Row,
				AlignItems:  core.AlignCenter,
				Gap:         Tokens.Space3,
				Padding:     core.Symmetric(Tokens.Space3, Tokens.Space4),
				PaddingEnv:  core.EnvEdges{Bottom: core.EnvSafeArea},
				Background:  pal.Surface,
				Borders:     core.Edges{Top: 1},
				BorderColor: pal.Separator,
			}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: core.Points(2)},
				Children: []core.Node{
					core.Text{Content: tr().SessionTerminalEnded(), StyleFunc: func() core.Style {
						return core.Style{Color: a.paletteOf(cx).Text, FontSize: Tokens.FontBody, FontWeight: core.FontWeightSemibold}
					}},
					core.Text{ContentFunc: detail, StyleFunc: func() core.Style {
						return core.Style{Color: a.paletteOf(cx).TextMuted, FontSize: Tokens.FontCaption}
					}},
				},
			},
			ActionButton(cx, a, "session-ended-remove", tr().SessionRemove(), ActionSecondary, func() {
				playSelectionHaptic(cx)
				onRemove()
			}),
		},
	}
}

// subagentMessageBar is where a working subagent is messaged: a field and a send button, above the
// keyboard or the phone's bottom edge.
func subagentMessageBar(cx *core.Scope, a *App, draft *core.Signal[string], sending *core.Signal[bool], send func()) core.Node {
	return core.View{
		TestID: "subagent-message-bar",
		StyleFunc: func() core.Style {
			pal := a.paletteOf(cx)
			bottom := core.Points(8)
			if cx.Env().KeyboardHeight() == 0 {
				bottom += cx.Env().SafeArea().Bottom
			}
			return core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          Tokens.Space2,
				Margin:       core.Edges{Left: Tokens.Space3, Right: Tokens.Space3, Bottom: bottom},
				Padding:      core.Edges{Top: core.Points(6), Right: core.Points(6), Bottom: core.Points(6), Left: core.Points(12)},
				Background:   pal.GlassSurface,
				BorderWidth:  1,
				BorderColor:  pal.GlassBorder,
				CornerRadius: core.Points(24),
				PaddingEnv:   core.EnvEdges{Bottom: core.EnvKeyboard},
			}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				Children: []core.Node{
					// The bare field, as in the main composer: the bar is the only box around it.
					base.Input{
						TestID:      "subagent-message-input",
						Label:       tr().SessionSubagentMessageHint(),
						Placeholder: tr().SessionSubagentMessageHint(),
						Value:       draft.Get,
						OnChange:    draft.Set,
						OnSubmit:    func(string) { send() },
						StyleFunc: func() core.Style {
							pal := a.paletteOf(cx)
							return core.Style{
								Width:            core.Pct(100),
								MinHeight:        core.Pt(34),
								Padding:          core.Symmetric(core.Points(7), core.Points(4)),
								Background:       core.Transparent,
								Color:            pal.Text,
								PlaceholderColor: pal.TextMuted,
								CaretColor:       pal.Accent,
								FontSize:         a.BodyFontSize(),
							}
						},
					},
				},
			},
			core.Show{
				When: func() bool { return !sending.Get() },
				Then: func(cx *core.Scope) core.Node {
					// The same round send key as the main composer: muted while empty, the accent once there is text.
					empty := func() bool { return strings.TrimSpace(draft.Get()) == "" }
					return base.Button{
						TestID:   "subagent-message-send",
						Label:    tr().SessionSubagentSend(),
						Disabled: empty,
						OnPress:  func(core.PressEvent) { playSelectionHaptic(cx); send() },
						Style: core.Style{
							Width:          core.Pt(34),
							Height:         core.Pt(34),
							FlexShrink:     core.NoShrink,
							CornerRadius:   17,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifyCenter,
						},
						StyleFunc: func() core.Style {
							p := a.paletteOf(cx)
							if empty() {
								return core.Style{Background: p.Fill}
							}
							return core.Style{Background: p.Accent}
						},
						Children: []core.Node{ui.Icon(lucide.ArrowUp, 17, func() core.Color {
							p := a.paletteOf(cx)
							if empty() {
								return p.TextMuted
							}
							return p.AccentFg
						})},
					}
				},
				Else: func(cx *core.Scope) core.Node {
					return core.Text{
						Content: "…",
						StyleFunc: func() core.Style {
							return core.Style{Color: a.paletteOf(cx).TextMuted, Padding: core.Symmetric(0, core.Points(10))}
						},
					}
				},
			},
		},
	}
}
