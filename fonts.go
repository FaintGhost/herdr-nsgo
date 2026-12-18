package main

import (
	_ "embed"

	"github.com/nsgo-dev/nsgo/core"
)

//go:embed assets/fonts/JetBrainsMonoNerdFontMono-Regular.ttf
var jetBrainsMonoNerdFontTTF []byte

//go:embed assets/fonts/FiraCode-Regular.ttf
var firaCodeTTF []byte

//go:embed assets/fonts/IBMPlexMono-Regular.ttf
var ibmPlexMonoTTF []byte

// BodyFontPreset selects the UI / Chat reading typeface.
type BodyFontPreset string

const (
	BodyFontSans  BodyFontPreset = "sans"
	BodyFontSerif BodyFontPreset = "serif"
	BodyFontMono  BodyFontPreset = "mono"
)

func AllBodyFontPresets() []BodyFontPreset {
	return []BodyFontPreset{BodyFontSans, BodyFontSerif, BodyFontMono}
}

func (f BodyFontPreset) Label() string {
	switch f {
	case BodyFontSerif:
		return tr().SettingsBodyFontSerif()
	case BodyFontMono:
		return tr().SettingsBodyFontMono()
	default:
		return tr().SettingsBodyFontSans()
	}
}

func (f BodyFontPreset) ShortLabel() string {
	switch f {
	case BodyFontSerif:
		return "Serif"
	case BodyFontMono:
		return "Mono"
	default:
		return "Sans"
	}
}

func (f BodyFontPreset) Desc() string {
	switch f {
	case BodyFontSerif:
		return tr().SettingsBodyFontSerifDesc()
	case BodyFontMono:
		return tr().SettingsBodyFontMonoDesc()
	default:
		return tr().SettingsBodyFontSansDesc()
	}
}

// MonoFontPreset selects the code & VT terminal monospace typeface.
type MonoFontPreset string

const (
	MonoFontJetBrains MonoFontPreset = "jetbrains"
	MonoFontFiraCode  MonoFontPreset = "firacode"
	MonoFontIBMPlex   MonoFontPreset = "ibmplex"
	MonoFontSystem    MonoFontPreset = "system"
)

func AllMonoFontPresets() []MonoFontPreset {
	return []MonoFontPreset{MonoFontJetBrains, MonoFontFiraCode, MonoFontIBMPlex, MonoFontSystem}
}

func (f MonoFontPreset) Label() string {
	switch f {
	case MonoFontFiraCode:
		return "Fira Code"
	case MonoFontIBMPlex:
		return "IBM Plex Mono"
	case MonoFontSystem:
		return tr().SettingsMonoFontSystem()
	default:
		return "JetBrains Mono Nerd"
	}
}

func (f MonoFontPreset) ShortLabel() string {
	switch f {
	case MonoFontFiraCode:
		return "Fira Code"
	case MonoFontIBMPlex:
		return "IBM Plex"
	case MonoFontSystem:
		return "System Mono"
	default:
		return "JetBrains"
	}
}

func (f MonoFontPreset) Desc() string {
	switch f {
	case MonoFontFiraCode:
		return tr().SettingsMonoFontFiraCodeDesc()
	case MonoFontIBMPlex:
		return tr().SettingsMonoFontIBMPlexDesc()
	case MonoFontSystem:
		return tr().SettingsMonoFontSystemDesc()
	default:
		return tr().SettingsMonoFontJetBrainsDesc()
	}
}

// vtFontFamily is the default JetBrainsMono Nerd Font stack (kept for compatibility).
const vtFontFamily = "JetBrainsMono Nerd Font Mono, JetBrainsMono NFM, monospace, sans-serif"

// ResolveMonoFontFamily returns the CSS/NSGo FontFamily stack for code blocks and VT terminals.
func ResolveMonoFontFamily(m MonoFontPreset) string {
	switch m {
	case MonoFontFiraCode:
		return "Fira Code, FiraCode-Regular, monospace, sans-serif"
	case MonoFontIBMPlex:
		return "IBM Plex Mono, IBMPlexMono-Regular, monospace, sans-serif"
	case MonoFontSystem:
		return core.FontMonospace
	default:
		return vtFontFamily
	}
}

// ResolveBodyFontFamily returns the FontFamily for reading prose (Chat bubbles, assistant replies, descriptions).
func ResolveBodyFontFamily(b BodyFontPreset, m MonoFontPreset) string {
	switch b {
	case BodyFontSerif:
		return "Georgia, Noto Serif CJK SC, Songti SC, serif"
	case BodyFontMono:
		return ResolveMonoFontFamily(m)
	default:
		return ""
	}
}

func registerAppFonts(cx *core.Scope) {
	if cx == nil {
		return
	}
	for _, data := range [][]byte{jetBrainsMonoNerdFontTTF, firaCodeTTF, ibmPlexMonoTTF} {
		if len(data) > 0 {
			_, _ = cx.RegisterFont(data)
		}
	}
}
