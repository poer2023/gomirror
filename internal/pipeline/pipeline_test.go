package pipeline

import (
	"bytes"
	"encoding/binary"
	"testing"

	"gomirror/internal/fec"
	"gomirror/internal/protocol"
)

func buildTestPackets(t *testing.T, frameID uint32, payload []byte, shardSize int, flags uint8) ([]protocol.VideoPacketHeader, [][]byte) {
	t.Helper()
	d := (len(payload) + shardSize - 1) / shardSize
	if d == 0 {
		d = 1
	}
	p := fec.ParityCount(d, 0)
	width := fec.LengthPrefixBytes + shardSize

	dataShards := make([][]byte, d)
	chunks := make([][]byte, d)
	for i := 0; i < d; i++ {
		start := i * shardSize
		end := start + shardSize
		if end > len(payload) {
			end = len(payload)
		}
		var chunk []byte
		if start < len(payload) {
			chunk = payload[start:end]
		}
		chunks[i] = chunk
		dataShards[i] = make([]byte, width)
		if err := fec.WrapShard(dataShards[i], chunk, width); err != nil {
			t.Fatalf("WrapShard: %v", err)
		}
	}
	parityShards := make([][]byte, p)
	for i := 0; i < p; i++ {
		parityShards[i] = make([]byte, width)
	}
	if err := fec.EncodeParity(dataShards, parityShards); err != nil {
		t.Fatalf("EncodeParity: %v", err)
	}

	hdrs := make([]protocol.VideoPacketHeader, d+p)
	pkts := make([][]byte, d+p)
	for i := 0; i < d; i++ {
		hdrs[i] = protocol.VideoPacketHeader{
			Magic:        protocol.VideoHeaderMagic,
			Version:      protocol.ProtocolVersion,
			Flags:        flags | protocol.FlagFEC,
			FrameID:      frameID,
			PacketSeq:    frameID*100 + uint32(i),
			FragIdx:      uint16(i),
			DataShards:   uint16(d),
			ParityShards: uint16(p),
			PayloadLen:   uint16(len(chunks[i])),
			PTSUs:        frameID * 16666,
		}
		pkts[i] = chunks[i]
	}
	for i := 0; i < p; i++ {
		hdrs[d+i] = protocol.VideoPacketHeader{
			Magic:        protocol.VideoHeaderMagic,
			Version:      protocol.ProtocolVersion,
			Flags:        flags | protocol.FlagFEC,
			FrameID:      frameID,
			PacketSeq:    frameID*100 + uint32(d+i),
			FragIdx:      uint16(d + i),
			DataShards:   uint16(d),
			ParityShards: uint16(p),
			PayloadLen:   uint16(len(parityShards[i])),
			PTSUs:        frameID * 16666,
		}
		pkts[d+i] = parityShards[i]
	}
	return hdrs, pkts
}

func TestReassemblerOutOfOrderAndBurstFEC(t *testing.T) {
	r := NewReassembler()
	orig := make([]byte, 8000)
	for i := range orig {
		orig[i] = byte(i * 7)
	}
	hdrs, pkts := buildTestPackets(t, 1, orig, 1000, protocol.FlagIDR|protocol.FlagHEVC)
	// d=8, p=2. Drop shards 2 and 3 (consecutive burst across stripe 0 and stripe 1).
	// Also deliver shard 0 last to verify out-of-order reassembly.
	order := []int{1, 4, 5, 6, 7, 8, 9, 0}
	var completed *CompletedFrame
	for _, idx := range order {
		cf, needPLI := r.PushPacket(hdrs[idx], pkts[idx])
		if needPLI {
			t.Fatal("unexpected PLI on recoverable frame")
		}
		if cf != nil {
			completed = cf
		}
	}
	if completed == nil {
		t.Fatal("expected completed frame after FEC recovery")
	}
	if !bytes.Equal(completed.Payload, orig) {
		t.Fatalf("payload mismatch: got len %d, want %d", len(completed.Payload), len(orig))
	}
	if !completed.IsIDR || !completed.IsHEVC {
		t.Fatalf("flags lost: %+v", completed)
	}
	if r.Stats.FECRecovered.Load() != 2 {
		t.Fatalf("expected 2 FEC recovered shards, got %d", r.Stats.FECRecovered.Load())
	}

	// Trailing parity shard for already-completed frame 1 must be ignored (not double-counted).
	cfDup, needPLIDup := r.PushPacket(hdrs[len(hdrs)-1], pkts[len(pkts)-1])
	if cfDup != nil || needPLIDup {
		t.Fatalf("trailing parity packet should be ignored, got cf=%v pli=%v", cfDup != nil, needPLIDup)
	}
	if r.Stats.FramesCompleted.Load() != 1 {
		t.Fatalf("expected FramesCompleted=1, got %d", r.Stats.FramesCompleted.Load())
	}
}

func TestReassemblerEvictionTriggersPLI(t *testing.T) {
	r := NewReassembler()
	// Start frame 10 with only 1 of 4 shards.
	p10 := make([]byte, 4000)
	h10, d10 := buildTestPackets(t, 10, p10, 1000, protocol.FlagHEVC)
	cf, needPLI := r.PushPacket(h10[0], d10[0])
	if cf != nil || needPLI {
		t.Fatalf("unexpected complete=%v pli=%v", cf != nil, needPLI)
	}

	// Send frame 15 (>3 frames ahead) -> should evict frame 10 and request PLI.
	p15 := make([]byte, 1000)
	h15, d15 := buildTestPackets(t, 15, p15, 1000, protocol.FlagIDR|protocol.FlagHEVC)
	cf, needPLI = r.PushPacket(h15[0], d15[0])
	if !needPLI {
		t.Fatal("expected needPLI when incomplete frame 10 evicted")
	}
	if cf == nil || cf.FrameID != 15 {
		t.Fatalf("expected frame 15 completed, got %+v", cf)
	}
}

func TestAXStoreDiffAndUniqueAutomationID(t *testing.T) {
	store := NewAXStore()
	var events int
	store.Subscribe(func(v AXSnapshotView) {
		events++
	})

	store.ApplyFull(protocol.AXFullMsg{
		Revision: 1,
		ScreenW:  400,
		ScreenH:  800,
		AppName:  "DemoApp",
		Nodes: []protocol.AXNode{
			{ID: "n1", Role: "XCUIElementTypeButton", Label: "Like", X: 20, Y: 100, W: 80, H: 40, Enabled: true},
			{ID: "n2", Role: "XCUIElementTypeButton", Label: "Like", X: 20, Y: 200, W: 80, H: 40, Enabled: true},
			{ID: "n3", Role: "XCUIElementTypeSwitch", Label: "Wi-Fi", Value: "0", X: 20, Y: 300, W: 60, H: 30, Enabled: true},
		},
	})

	snap := store.Snapshot()
	if len(snap.Nodes) != 3 {
		t.Fatalf("expected 3 nodes, got %d", len(snap.Nodes))
	}
	if snap.Nodes[0].AutomationID == snap.Nodes[1].AutomationID {
		t.Fatalf("twin buttons must have unique AutomationIDs: both %q", snap.Nodes[0].AutomationID)
	}
	if snap.Nodes[2].Role != "checkbox" {
		t.Fatalf("expected Switch -> checkbox, got %q", snap.Nodes[2].Role)
	}

	ok := store.ApplyDiff(protocol.AXDiffMsg{
		BaseRevision: 1,
		Revision:     2,
		Upserted: []protocol.AXNode{
			{ID: "n3", Role: "XCUIElementTypeSwitch", Label: "Wi-Fi", Value: "1", X: 20, Y: 300, W: 60, H: 30, Enabled: true},
		},
	})
	if !ok {
		t.Fatal("ApplyDiff should succeed")
	}
	node, found := store.Lookup("n3")
	if !found || node.Value != "1" {
		t.Fatalf("expected updated n3 value=1, got %+v (found=%v)", node, found)
	}
	if events != 2 {
		t.Fatalf("expected 2 subscriber callbacks, got %d", events)
	}
	_ = binary.BigEndian
}
