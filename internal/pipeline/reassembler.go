package pipeline

import (
	"sync/atomic"
	"time"

	"gomirror/internal/fec"
	"gomirror/internal/protocol"
)

const (
	defaultSlotCount   = 8
	maxDataShardsLimit = 1024
)

// CompletedFrame is a fully reassembled (and FEC-recovered if needed) video frame.
// Payload is valid until the next Reassembler.PushPacket call; copy if retaining asynchronously.
type CompletedFrame struct {
	FrameID  uint32
	PTSUs    uint32
	Flags    uint8
	IsHEVC   bool
	IsIDR    bool
	IsConfig bool
	Payload  []byte
}

// ReassemblerStats holds atomic counters for telemetry and adaptive bitrate/PLI feedback.
type ReassemblerStats struct {
	PacketsReceived atomic.Uint64
	BytesReceived   atomic.Uint64
	FramesCompleted atomic.Uint64
	FramesDropped   atomic.Uint64
	FECRecovered    atomic.Uint64
	PLITriggers     atomic.Uint64
}

type frameSlot struct {
	inUse        bool
	frameID      uint32
	flags        uint8
	ptsUs        uint32
	dataShards   int
	parityShards int
	shardWidth   int
	recvData     int
	recvParity   int
	firstRecvNs  int64

	dataBufs      [][]byte
	dataLens      []int
	dataPresent   []bool
	parityBufs    [][]byte
	parityPresent []bool
}

func newFrameSlot() *frameSlot {
	return &frameSlot{}
}

func (s *frameSlot) reset(frameID uint32, hdr protocol.VideoPacketHeader, shardWidth int) {
	s.inUse = true
	s.frameID = frameID
	s.flags = hdr.Flags
	s.ptsUs = hdr.PTSUs
	s.dataShards = int(hdr.DataShards)
	s.parityShards = int(hdr.ParityShards)
	s.shardWidth = shardWidth
	s.recvData = 0
	s.recvParity = 0
	s.firstRecvNs = time.Now().UnixNano()

	if cap(s.dataBufs) < s.dataShards {
		s.dataBufs = make([][]byte, s.dataShards)
		s.dataLens = make([]int, s.dataShards)
		s.dataPresent = make([]bool, s.dataShards)
	} else {
		s.dataBufs = s.dataBufs[:s.dataShards]
		s.dataLens = s.dataLens[:s.dataShards]
		s.dataPresent = s.dataPresent[:s.dataShards]
	}
	for i := 0; i < s.dataShards; i++ {
		if cap(s.dataBufs[i]) < shardWidth {
			s.dataBufs[i] = make([]byte, shardWidth)
		} else {
			s.dataBufs[i] = s.dataBufs[i][:shardWidth]
		}
		s.dataLens[i] = 0
		s.dataPresent[i] = false
	}

	if cap(s.parityBufs) < s.parityShards {
		s.parityBufs = make([][]byte, s.parityShards)
		s.parityPresent = make([]bool, s.parityShards)
	} else {
		s.parityBufs = s.parityBufs[:s.parityShards]
		s.parityPresent = s.parityPresent[:s.parityShards]
	}
	for p := 0; p < s.parityShards; p++ {
		if cap(s.parityBufs[p]) < shardWidth {
			s.parityBufs[p] = make([]byte, shardWidth)
		} else {
			s.parityBufs[p] = s.parityBufs[p][:shardWidth]
		}
		s.parityPresent[p] = false
	}
}

// Reassembler reassembles fragmented UDP video frames with zero-allocation steady state,
// interleaved XOR FEC recovery, and Latest-Frame-Wins eviction.
type Reassembler struct {
	slots          []*frameSlot
	assembledBuf   []byte
	lastCompleteID uint32
	hasCompleted   bool
	Stats          ReassemblerStats
}

// NewReassembler allocates a pre-sized frame reassembler ring.
func NewReassembler() *Reassembler {
	slots := make([]*frameSlot, defaultSlotCount)
	for i := range slots {
		slots[i] = newFrameSlot()
	}
	return &Reassembler{
		slots:        slots,
		assembledBuf: make([]byte, 0, 512*1024),
	}
}

// PushPacket ingests one decrypted packet header + payload.
// Returns (completedFrame, needPLI). Single-goroutine consumer assumed.
func (r *Reassembler) PushPacket(hdr protocol.VideoPacketHeader, payload []byte) (*CompletedFrame, bool) {
	r.Stats.PacketsReceived.Add(1)
	r.Stats.BytesReceived.Add(uint64(len(payload)))

	if hdr.DataShards == 0 || hdr.DataShards > maxDataShardsLimit || hdr.ParityShards > fec.MaxParityShards {
		return nil, false
	}
	totalShards := int(hdr.DataShards) + int(hdr.ParityShards)
	if int(hdr.FragIdx) >= totalShards {
		return nil, false
	}

	// Drop packets belonging to frames already completed or strictly older (Latest-Frame-Wins).
	// Critically ignores trailing FEC parity shards arriving after all data shards already completed the frame.
	if r.hasCompleted && int32(hdr.FrameID-r.lastCompleteID) <= 0 {
		return nil, false
	}

	// Determine fixed shard width for FEC alignment.
	shardWidth := fec.LengthPrefixBytes + protocol.DefaultMaxPayloadBytes
	if int(hdr.FragIdx) >= int(hdr.DataShards) {
		if len(payload) < fec.LengthPrefixBytes {
			return nil, false
		}
		shardWidth = len(payload)
	} else if fec.LengthPrefixBytes+len(payload) > shardWidth {
		shardWidth = fec.LengthPrefixBytes + len(payload)
	}

	needPLI := false
	slot := r.findOrAllocSlot(hdr, shardWidth, &needPLI)
	if slot == nil {
		return nil, needPLI
	}

	// Grow slot shardWidth if a packet reveals a larger MTU/shard size (e.g. custom sender).
	if shardWidth > slot.shardWidth {
		slot.growShardWidth(shardWidth)
	}

	frag := int(hdr.FragIdx)
	if frag < slot.dataShards {
		if !slot.dataPresent[frag] {
			if slot.parityShards > 0 {
				_ = fec.WrapShard(slot.dataBufs[frag], payload, slot.shardWidth)
			} else {
				if cap(slot.dataBufs[frag]) < len(payload) {
					slot.dataBufs[frag] = make([]byte, len(payload))
				}
				copy(slot.dataBufs[frag][:len(payload)], payload)
			}
			slot.dataLens[frag] = len(payload)
			slot.dataPresent[frag] = true
			slot.recvData++
			slot.flags |= hdr.Flags
		}
	} else {
		pIdx := frag - slot.dataShards
		if pIdx < slot.parityShards && !slot.parityPresent[pIdx] {
			copy(slot.parityBufs[pIdx][:len(payload)], payload)
			slot.parityPresent[pIdx] = true
			slot.recvParity++
		}
	}

	// Fast path: all data shards arrived.
	if slot.recvData == slot.dataShards {
		return r.finalizeSlot(slot, false), needPLI
	}

	// FEC path: attempt striped XOR recovery as soon as enough total shards arrived.
	if slot.parityShards > 0 && slot.recvData+slot.recvParity >= slot.dataShards {
		recCount, ok := fec.Recover(slot.dataBufs, slot.dataPresent, slot.parityBufs, slot.parityPresent)
		if ok {
			r.Stats.FECRecovered.Add(uint64(recCount))
			return r.finalizeSlot(slot, true), needPLI
		}
	}

	return nil, needPLI
}

func (s *frameSlot) growShardWidth(newWidth int) {
	for i := 0; i < s.dataShards; i++ {
		if cap(s.dataBufs[i]) < newWidth {
			nb := make([]byte, newWidth)
			copy(nb, s.dataBufs[i])
			s.dataBufs[i] = nb
		} else {
			oldLen := len(s.dataBufs[i])
			s.dataBufs[i] = s.dataBufs[i][:newWidth]
			clear(s.dataBufs[i][oldLen:newWidth])
		}
	}
	for p := 0; p < s.parityShards; p++ {
		if cap(s.parityBufs[p]) < newWidth {
			nb := make([]byte, newWidth)
			copy(nb, s.parityBufs[p])
			s.parityBufs[p] = nb
		} else {
			oldLen := len(s.parityBufs[p])
			s.parityBufs[p] = s.parityBufs[p][:newWidth]
			clear(s.parityBufs[p][oldLen:newWidth])
		}
	}
	s.shardWidth = newWidth
}

func (r *Reassembler) findOrAllocSlot(hdr protocol.VideoPacketHeader, shardWidth int, needPLI *bool) *frameSlot {
	var empty *frameSlot
	var oldest *frameSlot

	for _, s := range r.slots {
		if s.inUse && s.frameID == hdr.FrameID {
			return s
		}
		if !s.inUse && empty == nil {
			empty = s
		}
		if s.inUse {
			if oldest == nil || frameBefore(s.frameID, oldest.frameID) {
				oldest = s
			}
		}
	}

	// Also evict any slots lagging > 3 frames behind this new incoming frame to prevent jitter buildup.
	for _, s := range r.slots {
		if s.inUse && frameDiff(hdr.FrameID, s.frameID) > 3 {
			s.inUse = false
			r.Stats.FramesDropped.Add(1)
			r.Stats.PLITriggers.Add(1)
			*needPLI = true
			if empty == nil {
				empty = s
			}
		}
	}

	if empty != nil {
		empty.reset(hdr.FrameID, hdr, shardWidth)
		return empty
	}

	// All slots full: evict oldest incomplete frame (Latest-Frame-Wins).
	if oldest != nil {
		if frameBefore(hdr.FrameID, oldest.frameID) {
			return nil
		}
		oldest.inUse = false
		r.Stats.FramesDropped.Add(1)
		r.Stats.PLITriggers.Add(1)
		*needPLI = true
		oldest.reset(hdr.FrameID, hdr, shardWidth)
		return oldest
	}
	return nil
}

func (r *Reassembler) finalizeSlot(slot *frameSlot, fecUsed bool) *CompletedFrame {
	r.assembledBuf = r.assembledBuf[:0]
	for i := 0; i < slot.dataShards; i++ {
		if slot.parityShards > 0 {
			chunk, err := fec.UnwrapShard(slot.dataBufs[i])
			if err != nil {
				slot.inUse = false
				r.Stats.FramesDropped.Add(1)
				return nil
			}
			r.assembledBuf = append(r.assembledBuf, chunk...)
		} else {
			n := slot.dataLens[i]
			r.assembledBuf = append(r.assembledBuf, slot.dataBufs[i][:n]...)
		}
	}

	// Evict any older incomplete frames now that a newer frame succeeded (Latest-Frame-Wins).
	for _, s := range r.slots {
		if s != slot && s.inUse && frameBefore(s.frameID, slot.frameID) {
			s.inUse = false
			r.Stats.FramesDropped.Add(1)
		}
	}

	slot.inUse = false
	r.lastCompleteID = slot.frameID
	r.hasCompleted = true
	r.Stats.FramesCompleted.Add(1)

	return &CompletedFrame{
		FrameID:  slot.frameID,
		PTSUs:    slot.ptsUs,
		Flags:    slot.flags,
		IsHEVC:   (slot.flags & protocol.FlagHEVC) != 0,
		IsIDR:    (slot.flags & protocol.FlagIDR) != 0,
		IsConfig: (slot.flags & protocol.FlagConfig) != 0,
		Payload:  r.assembledBuf,
	}
}

func frameBefore(a, b uint32) bool {
	return int32(a-b) < 0
}

func frameDiff(newer, older uint32) uint32 {
	if int32(newer-older) <= 0 {
		return 0
	}
	return newer - older
}
