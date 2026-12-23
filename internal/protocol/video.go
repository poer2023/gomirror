package protocol

import (
	"encoding/binary"
	"errors"
)

const (
	VideoHeaderMagic    uint16 = 0x474D // "GM"
	FeedbackHeaderMagic uint16 = 0x4746 // "GF"

	ProtocolVersion uint8 = 1

	VideoHeaderSize    = 24
	FeedbackPacketSize = 16

	// DefaultMaxPayloadBytes fits cleanly inside a standard 1500B Ethernet/Wi-Fi MTU
	// after IP (20B) + UDP (8B) + VideoHeader (24B) + Poly1305 Tag (16B) = 68B overhead.
	DefaultMaxPayloadBytes = 1350

	FlagIDR    uint8 = 0x01
	FlagFEC    uint8 = 0x02
	FlagHEVC   uint8 = 0x04
	FlagConfig uint8 = 0x08

	FeedbackPLI       uint8 = 1
	FeedbackStats     uint8 = 2
	FeedbackHeartbeat uint8 = 3
)

var (
	ErrShortPacket = errors.New("protocol: packet too short")
	ErrBadMagic    = errors.New("protocol: invalid magic")
	ErrBadVersion  = errors.New("protocol: unsupported protocol version")
)

// VideoPacketHeader is the 24-byte big-endian header at the start of every UDP video datagram.
// Wire layout:
//   [0..2]   Magic (0x474D)
//   [2]      VersionFlags ((version << 4) | (flags & 0x0F))
//   [3]      Reserved
//   [4..8]   FrameID
//   [8..12]  PacketSeq (used as ChaCha20 nonce seq)
//   [12..14] FragIdx (0..DataShards-1 for data, DataShards..DataShards+ParityShards-1 for FEC parity)
//   [14..16] DataShards
//   [16..18] ParityShards
//   [18..20] PayloadLen (unencrypted plaintext payload length for this shard, or shard buf len for FEC)
//   [20..24] PTSUs (presentation timestamp in microseconds, wrapping)
type VideoPacketHeader struct {
	Magic        uint16
	Version      uint8
	Flags        uint8
	Reserved     uint8
	FrameID      uint32
	PacketSeq    uint32
	FragIdx      uint16
	DataShards   uint16
	ParityShards uint16
	PayloadLen   uint16
	PTSUs        uint32
}

// Marshal encodes the 24-byte header into dst (must have len >= VideoHeaderSize).
func (h VideoPacketHeader) Marshal(dst []byte) error {
	if len(dst) < VideoHeaderSize {
		return ErrShortPacket
	}
	magic := h.Magic
	if magic == 0 {
		magic = VideoHeaderMagic
	}
	ver := h.Version
	if ver == 0 {
		ver = ProtocolVersion
	}
	binary.BigEndian.PutUint16(dst[0:2], magic)
	dst[2] = ((ver & 0x0F) << 4) | (h.Flags & 0x0F)
	dst[3] = h.Reserved
	binary.BigEndian.PutUint32(dst[4:8], h.FrameID)
	binary.BigEndian.PutUint32(dst[8:12], h.PacketSeq)
	binary.BigEndian.PutUint16(dst[12:14], h.FragIdx)
	binary.BigEndian.PutUint16(dst[14:16], h.DataShards)
	binary.BigEndian.PutUint16(dst[16:18], h.ParityShards)
	binary.BigEndian.PutUint16(dst[18:20], h.PayloadLen)
	binary.BigEndian.PutUint32(dst[20:24], h.PTSUs)
	return nil
}

// UnmarshalVideoHeader decodes a 24-byte VideoPacketHeader from src.
func UnmarshalVideoHeader(src []byte) (VideoPacketHeader, error) {
	if len(src) < VideoHeaderSize {
		return VideoPacketHeader{}, ErrShortPacket
	}
	magic := binary.BigEndian.Uint16(src[0:2])
	if magic != VideoHeaderMagic {
		return VideoPacketHeader{}, ErrBadMagic
	}
	vf := src[2]
	ver := (vf >> 4) & 0x0F
	if ver != ProtocolVersion {
		return VideoPacketHeader{}, ErrBadVersion
	}
	return VideoPacketHeader{
		Magic:        magic,
		Version:      ver,
		Flags:        vf & 0x0F,
		Reserved:     src[3],
		FrameID:      binary.BigEndian.Uint32(src[4:8]),
		PacketSeq:    binary.BigEndian.Uint32(src[8:12]),
		FragIdx:      binary.BigEndian.Uint16(src[12:14]),
		DataShards:   binary.BigEndian.Uint16(src[14:16]),
		ParityShards: binary.BigEndian.Uint16(src[16:18]),
		PayloadLen:   binary.BigEndian.Uint16(src[18:20]),
		PTSUs:        binary.BigEndian.Uint32(src[20:24]),
	}, nil
}

// FeedbackPacket is the 16-byte big-endian packet sent from desktop to iPhone over UDP.
// Wire layout:
//   [0..2]   Magic (0x4746)
//   [2]      Type (FeedbackPLI / FeedbackStats / FeedbackHeartbeat)
//   [3]      Reserved
//   [4..8]   LastFrameID
//   [8..10]  LossRateBPS (0..10000)
//   [10..12] TargetBitrateKbps
//   [12..16] RTTUs
type FeedbackPacket struct {
	Magic             uint16
	Type              uint8
	Reserved          uint8
	LastFrameID       uint32
	LossRateBPS       uint16
	TargetBitrateKbps uint16
	RTTUs             uint32
}

// Marshal encodes the 16-byte FeedbackPacket into dst (must have len >= FeedbackPacketSize).
func (f FeedbackPacket) Marshal(dst []byte) error {
	if len(dst) < FeedbackPacketSize {
		return ErrShortPacket
	}
	magic := f.Magic
	if magic == 0 {
		magic = FeedbackHeaderMagic
	}
	binary.BigEndian.PutUint16(dst[0:2], magic)
	dst[2] = f.Type
	dst[3] = f.Reserved
	binary.BigEndian.PutUint32(dst[4:8], f.LastFrameID)
	binary.BigEndian.PutUint16(dst[8:10], f.LossRateBPS)
	binary.BigEndian.PutUint16(dst[10:12], f.TargetBitrateKbps)
	binary.BigEndian.PutUint32(dst[12:16], f.RTTUs)
	return nil
}

// UnmarshalFeedbackPacket decodes a 16-byte FeedbackPacket from src.
func UnmarshalFeedbackPacket(src []byte) (FeedbackPacket, error) {
	if len(src) < FeedbackPacketSize {
		return FeedbackPacket{}, ErrShortPacket
	}
	magic := binary.BigEndian.Uint16(src[0:2])
	if magic != FeedbackHeaderMagic {
		return FeedbackPacket{}, ErrBadMagic
	}
	return FeedbackPacket{
		Magic:             magic,
		Type:              src[2],
		Reserved:          src[3],
		LastFrameID:       binary.BigEndian.Uint32(src[4:8]),
		LossRateBPS:       binary.BigEndian.Uint16(src[8:10]),
		TargetBitrateKbps: binary.BigEndian.Uint16(src[10:12]),
		RTTUs:             binary.BigEndian.Uint32(src[12:16]),
	}, nil
}
