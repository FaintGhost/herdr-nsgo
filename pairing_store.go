package main

import (
	"encoding/json"
	"sort"

	"github.com/nsgo-dev/nsgo/core"
)

const tofuStorageKey = "herdr-nsgo.tofu.v1"

// NewStorageTOFUStore loads and persists TOFU fingerprints in NSGo's core.Storage. A host it holds
// no fingerprint for is asked about first.
func NewStorageTOFUStore(cx *core.Scope) *TOFUStore {
	if cx == nil {
		return NewSavedTOFUStore(nil, nil)
	}
	var list []TOFURecord
	if raw, ok := cx.Storage().GetItem(tofuStorageKey); ok && raw != "" {
		if json.Unmarshal([]byte(raw), &list) != nil {
			list = nil
		}
	}
	return NewSavedTOFUStore(list, func(m map[string]TOFURecord) {
		list := make([]TOFURecord, 0, len(m))
		for _, rec := range m {
			list = append(list, rec)
		}
		sort.Slice(list, func(i, j int) bool { return list[i].HostID < list[j].HostID })
		if raw, err := json.Marshal(list); err == nil {
			// Pins arrive on the SSH handshake goroutine; storage belongs to the UI thread.
			cx.Post(func() { cx.Storage().SetItem(tofuStorageKey, string(raw)) })
		}
	})
}
