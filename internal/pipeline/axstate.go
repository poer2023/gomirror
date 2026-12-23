package pipeline

import (
	"fmt"
	"strings"
	"sync"

	"gomirror/internal/protocol"
)

// MappedNode is a normalized, uniquely identified accessibility element ready for macOS AX / Windows UIA.
type MappedNode struct {
	ID           string
	ParentID     string
	AutomationID string // Guaranteed unique across the window (fixes Windows UIA twin rejection)
	Role         string // Canonical role: button, textfield, statictext, checkbox, slider, tab, listitem, scrollarea, image, link, group
	Label        string
	Value        string
	NormX        float64
	NormY        float64
	NormW        float64
	NormH        float64
	Enabled      bool
	Selected     bool
	Actions      []string
}

// AXSnapshotView is an immutable snapshot passed to native desktop AX/UIA layers.
type AXSnapshotView struct {
	Revision uint64
	ScreenW  float64
	ScreenH  float64
	AppName  string
	BundleID string
	Nodes    []MappedNode
}

// AXStore maintains the latest iOS accessibility tree and generates unique AutomationIDs.
type AXStore struct {
	mu       sync.RWMutex
	revision uint64
	screenW  float64
	screenH  float64
	appName  string
	bundleID string
	nodesByID map[string]protocol.AXNode
	order     []string
	mapped    []MappedNode
	listeners []func(AXSnapshotView)
}

// NewAXStore initializes an empty AXStore with default iPhone logical dimensions.
func NewAXStore() *AXStore {
	return &AXStore{
		screenW:   393,
		screenH:   852,
		nodesByID: make(map[string]protocol.AXNode),
	}
}

// Subscribe registers a callback fired whenever the tree changes.
func (s *AXStore) Subscribe(fn func(AXSnapshotView)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listeners = append(s.listeners, fn)
}

// Snapshot returns a copy of the current mapped accessibility tree.
func (s *AXStore) Snapshot() AXSnapshotView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]MappedNode, len(s.mapped))
	copy(out, s.mapped)
	return AXSnapshotView{
		Revision: s.revision,
		ScreenW:  s.screenW,
		ScreenH:  s.screenH,
		AppName:  s.appName,
		BundleID: s.bundleID,
		Nodes:    out,
	}
}

// Lookup returns a mapped node by its original iOS node ID.
func (s *AXStore) Lookup(nodeID string) (MappedNode, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, n := range s.mapped {
		if n.ID == nodeID {
			return n, true
		}
	}
	return MappedNode{}, false
}

// ApplyFull replaces the entire AX tree and notifies listeners.
func (s *AXStore) ApplyFull(msg protocol.AXFullMsg) {
	s.mu.Lock()
	if msg.ScreenW > 0 {
		s.screenW = msg.ScreenW
	}
	if msg.ScreenH > 0 {
		s.screenH = msg.ScreenH
	}
	s.revision = msg.Revision
	s.appName = msg.AppName
	s.bundleID = msg.BundleID

	s.nodesByID = make(map[string]protocol.AXNode, len(msg.Nodes))
	s.order = make([]string, 0, len(msg.Nodes))
	for _, n := range msg.Nodes {
		s.nodesByID[n.ID] = n
		s.order = append(s.order, n.ID)
	}
	snap, listeners := s.rebuildLocked()
	s.mu.Unlock()

	for _, fn := range listeners {
		fn(snap)
	}
}

// ApplyDiff merges an incremental AX update and notifies listeners.
// Returns false if BaseRevision does not match (caller may request full sync).
func (s *AXStore) ApplyDiff(msg protocol.AXDiffMsg) bool {
	s.mu.Lock()
	if msg.BaseRevision != 0 && msg.BaseRevision != s.revision {
		s.mu.Unlock()
		return false
	}
	if msg.ScreenW > 0 {
		s.screenW = msg.ScreenW
	}
	if msg.ScreenH > 0 {
		s.screenH = msg.ScreenH
	}
	s.revision = msg.Revision

	for _, id := range msg.RemovedIDs {
		delete(s.nodesByID, id)
	}
	for _, n := range msg.Upserted {
		if _, exists := s.nodesByID[n.ID]; !exists && len(msg.OrderedIDs) == 0 {
			s.order = append(s.order, n.ID)
		}
		s.nodesByID[n.ID] = n
	}
	if len(msg.OrderedIDs) > 0 {
		s.order = append(s.order[:0], msg.OrderedIDs...)
	} else if len(msg.RemovedIDs) > 0 {
		filtered := s.order[:0]
		for _, id := range s.order {
			if _, ok := s.nodesByID[id]; ok {
				filtered = append(filtered, id)
			}
		}
		s.order = filtered
	}
	snap, listeners := s.rebuildLocked()
	s.mu.Unlock()

	for _, fn := range listeners {
		fn(snap)
	}
	return true
}

func (s *AXStore) rebuildLocked() (AXSnapshotView, []func(AXSnapshotView)) {
	sw := s.screenW
	sh := s.screenH
	if sw <= 0 {
		sw = 393
	}
	if sh <= 0 {
		sh = 852
	}

	seenKeys := make(map[string]int, len(s.order))
	mapped := make([]MappedNode, 0, len(s.order))
	for _, id := range s.order {
		raw, ok := s.nodesByID[id]
		if !ok {
			continue
		}
		role := NormalizeRole(raw.Role)
		baseKey := raw.Identifier
		if baseKey == "" {
			baseKey = raw.Label
		}
		if baseKey == "" {
			baseKey = raw.ID
		}
		baseKey = sanitizeKey(baseKey)
		disambigKey := fmt.Sprintf("ios:%s:%s", role, baseKey)
		occ := seenKeys[disambigKey]
		seenKeys[disambigKey] = occ + 1
		autoID := fmt.Sprintf("%s#%d", disambigKey, occ)

		nx := clamp01(raw.X / sw)
		ny := clamp01(raw.Y / sh)
		nw := clamp01(raw.W / sw)
		nh := clamp01(raw.H / sh)

		mapped = append(mapped, MappedNode{
			ID:           raw.ID,
			ParentID:     raw.ParentID,
			AutomationID: autoID,
			Role:         role,
			Label:        raw.Label,
			Value:        raw.Value,
			NormX:        nx,
			NormY:        ny,
			NormW:        nw,
			NormH:        nh,
			Enabled:      raw.Enabled,
			Selected:     raw.Selected,
			Actions:      append([]string(nil), raw.Actions...),
		})
	}
	s.mapped = mapped

	outNodes := make([]MappedNode, len(mapped))
	copy(outNodes, mapped)
	snap := AXSnapshotView{
		Revision: s.revision,
		ScreenW:  sw,
		ScreenH:  sh,
		AppName:  s.appName,
		BundleID: s.bundleID,
		Nodes:    outNodes,
	}
	listeners := make([]func(AXSnapshotView), len(s.listeners))
	copy(listeners, s.listeners)
	return snap, listeners
}

// NormalizeRole maps XCUIElementType* or short names into canonical desktop roles.
func NormalizeRole(iosRole string) string {
	r := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(iosRole), "XCUIElementType"))
	switch r {
	case "button", "keyboardkey":
		return "button"
	case "textfield", "securetextfield", "searchfield", "textview":
		return "textfield"
	case "statictext", "text":
		return "statictext"
	case "switch", "checkbox", "toggle":
		return "checkbox"
	case "slider":
		return "slider"
	case "tab", "tabbaritem":
		return "tab"
	case "cell", "listitem":
		return "listitem"
	case "scrollview", "table", "collectionview", "scrollarea":
		return "scrollarea"
	case "image", "icon":
		return "image"
	case "link":
		return "link"
	default:
		return "group"
	}
}

func sanitizeKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else if r == ' ' {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "node"
	}
	out := b.String()
	if len(out) > 40 {
		return out[:40]
	}
	return out
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
