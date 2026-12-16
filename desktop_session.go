package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"path"
	"strings"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

const desktopSpaceLabel = "herdr.space"

// Space IDs are local to the owning core. Herdr chooses a separate tab for
// each new terminal without a herdr.tab label. Never copy a sibling's tab.
func desktopSpace(terms []hc.Terminal, machine, cwd string) string {
	dir := path.Clean(cwd)
	var space string
	if cwd != "" {
		for _, term := range terms {
			on, _ := hc.SplitMachineAddr(term.Address)
			id := term.Labels[desktopSpaceLabel]
			if machine != "" {
				id = strings.TrimPrefix(id, machine+"/")
			}
			if on != machine || term.Finished() || id == "" || strings.Contains(id, "/") || term.CurrentDir() == "" || path.Clean(term.CurrentDir()) != dir {
				continue
			}
			if space != "" && space != id {
				space = ""
				break
			}
			space = id
		}
	}
	if space != "" {
		return space
	}
	// The same folder should still converge when two launches race the next
	// terminal.list. Keep the path itself out of the label.
	digest := sha256.Sum256([]byte("herdr-nsgo\x00" + dir))
	return fmt.Sprintf("sp%x", digest[:16])
}

func (a *App) desktopTerms(instance string) []hc.Terminal {
	snaps, _ := a.snapshotsSafe()
	for _, s := range snaps {
		if s.InstanceID == instance {
			return s.Terminals
		}
	}
	return nil
}

// Only user-created sessions opt into the desktop. Client.Run is also used
// for background programs, which must not open a pane or gain keep.
func desktopRunParams(p hc.RunParams, terms []hc.Terminal) hc.RunParams {
	p.Keep = true
	if p.Labels[desktopSpaceLabel] == "" {
		labels := map[string]string{}
		maps.Copy(labels, p.Labels)
		labels[desktopSpaceLabel] = desktopSpace(terms, p.On, p.Cwd)
		p.Labels = labels
	}
	return p
}

// Older desktop panes may exist only in the machine's herdr-app document.
// Read just pane membership. The desktop remains the sole layout writer.
type desktopPane struct {
	Content struct {
		Terminal string `json:"terminal"`
	} `json:"content"`
	Children []desktopPane `json:"children"`
}

func (p desktopPane) contains(addr string) bool {
	if p.Content.Terminal == addr {
		return true
	}
	for _, child := range p.Children {
		if child.contains(addr) {
			return true
		}
	}
	return false
}

func desktopHasPane(ctx context.Context, c *hc.Client, addr string) (bool, error) {
	machine, local := hc.SplitMachineAddr(addr)
	params := map[string]string{"name": "herdr-app"}
	if machine != "" {
		params["on"] = machine
	}
	var doc struct {
		Value struct {
			Spaces []struct{ Tabs []struct{ Root desktopPane } }
		}
	}
	if err := c.Call(ctx, "doc.get", params, &doc); err != nil {
		return false, err
	}
	for _, space := range doc.Value.Spaces {
		for _, tab := range space.Tabs {
			if tab.Root.contains(local) {
				return true, nil
			}
		}
	}
	return false, nil
}

// addToDesktop acts on a live terminal, never on a replacement or on a
// matching suffix from another machine. Do not relaunch the process.
func (a *App) addToDesktop(ctx context.Context, target AggregatedTerminal) (bool, error) {
	key, current, _ := a.ResolveRouteKey(target.Key)
	if current.CanonicalID() != target.CanonicalID() || key.Addr == "" {
		return false, errors.New(tr().SessionDesktopChanged())
	}
	c := a.pool.ClientFor(key.InstanceID)
	if c == nil {
		return false, errors.New(tr().SessionInstanceOfflineRetry())
	}
	readLive := func() (hc.Terminal, error) {
		t, err := c.Get(ctx, key.Addr)
		if err != nil {
			return hc.Terminal{}, err
		}
		if t.Address != key.Addr || t.Finished() || t.CreatedMS != target.Terminal.CreatedMS {
			return hc.Terminal{}, errors.New(tr().SessionDesktopChangedOrEnded())
		}
		return t, nil
	}
	t, err := readLive()
	if err != nil {
		return false, err
	}
	if t.Labels[desktopSpaceLabel] == "" {
		exists, err := desktopHasPane(ctx, c, key.Addr)
		if err != nil || exists {
			return false, err
		}
		// The desktop may have adopted this terminal during the layout RPC.
		t, err = readLive()
		if err != nil {
			return false, err
		}
	}
	if t.Labels[desktopSpaceLabel] != "" && t.Keep {
		return false, nil
	}
	defer a.pool.RefreshInstance(key.InstanceID)
	if t.Labels[desktopSpaceLabel] == "" {
		machine, _ := hc.SplitMachineAddr(key.Addr)
		space := desktopSpace(a.desktopTerms(key.InstanceID), machine, t.CurrentDir())
		var updated hc.Terminal
		params := map[string]any{"terminal": key.Addr, "labels": map[string]string{desktopSpaceLabel: space}}
		if err := c.Call(ctx, "terminal.label", params, &updated); err != nil {
			return false, err
		}
		if updated.Labels[desktopSpaceLabel] != space || updated.Finished() {
			return false, errors.New(tr().SessionDesktopUnconfirmed())
		}
		t = updated
	}
	// A previous attempt may have set the space before losing the link.
	if !t.Keep {
		var kept hc.Terminal
		params := map[string]any{"terminal": key.Addr, "keep": true}
		if err := c.Call(ctx, "terminal.keep", params, &kept); err != nil {
			return true, fmt.Errorf("%s%w", tr().SessionDesktopResumeFailed(), err)
		}
		if !kept.Keep {
			return true, errors.New(tr().SessionDesktopResumeUnconfirmed())
		}
	}
	return true, nil
}

func (a *App) showOnDesktop(target AggregatedTerminal) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		changed, err := a.addToDesktop(ctx, target)
		switch {
		case err != nil:
			a.notifyToastWithKind(err.Error(), toastError)
		case changed:
			a.notifyToastWithKind(tr().SessionDesktopLinked(), toastSuccess)
		default:
			a.notifyToastWithKind(tr().SessionDesktopAlready(), toastInfo)
		}
	}()
}
