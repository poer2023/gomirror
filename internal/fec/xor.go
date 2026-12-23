package fec

import (
	"encoding/binary"
	"errors"
)

const (
	// LengthPrefixBytes is prepended internally inside each fixed-width shard buffer
	// so XOR recovery restores exact original payload lengths even when shards differ in size.
	LengthPrefixBytes = 2
	MaxParityShards   = 8
)

var (
	ErrInvalidConfig = errors.New("fec: invalid shard configuration")
	ErrShardTooSmall = errors.New("fec: shard buffer too small")
)

// ParityCount computes the number of interleaved parity shards for D data shards
// given observed packet loss rate in basis points (0..10000).
func ParityCount(dataShards int, lossBPS uint16) int {
	if dataShards <= 0 {
		return 0
	}
	// Baseline ~15% redundancy (min 1, max 4) scaling up to 6 under heavy Wi-Fi loss.
	pct := 15
	if lossBPS >= 500 { // >= 5% loss
		pct = 25
	} else if lossBPS >= 200 { // >= 2% loss
		pct = 20
	}
	p := (dataShards*pct + 99) / 100
	if p < 1 {
		p = 1
	}
	capLimit := 4
	if lossBPS >= 500 {
		capLimit = 6
	}
	if p > capLimit {
		p = capLimit
	}
	if p > MaxParityShards {
		p = MaxParityShards
	}
	return p
}

// WrapShard writes the 2-byte length prefix and payload into dst, zero-padding the tail up to shardWidth.
// shardWidth must be >= LengthPrefixBytes + len(payload).
func WrapShard(dst []byte, payload []byte, shardWidth int) error {
	if shardWidth < LengthPrefixBytes+len(payload) || len(dst) < shardWidth {
		return ErrShardTooSmall
	}
	binary.BigEndian.PutUint16(dst[0:2], uint16(len(payload)))
	copy(dst[2:2+len(payload)], payload)
	clear(dst[2+len(payload) : shardWidth])
	return nil
}

// UnwrapShard extracts the original payload slice from a wrapped/recovered shard buffer.
func UnwrapShard(shard []byte) ([]byte, error) {
	if len(shard) < LengthPrefixBytes {
		return nil, ErrShardTooSmall
	}
	n := int(binary.BigEndian.Uint16(shard[0:2]))
	if LengthPrefixBytes+n > len(shard) {
		return nil, ErrShardTooSmall
	}
	return shard[2 : 2+n], nil
}

// EncodeParity generates interleaved striped XOR parity shards into parityOut.
// Each dataShards[i] and parityOut[p] must have identical length shardWidth.
// Parity shard p (0 <= p < P) equals XOR of all dataShards[i] where i % P == p.
// Interleaving allows recovering up to P consecutive burst-lost packets with 0 ms RTT.
func EncodeParity(dataShards [][]byte, parityOut [][]byte) error {
	d := len(dataShards)
	pCount := len(parityOut)
	if d == 0 || pCount == 0 {
		return ErrInvalidConfig
	}
	width := len(dataShards[0])
	for i := range dataShards {
		if len(dataShards[i]) != width {
			return ErrShardTooSmall
		}
	}
	for p := range parityOut {
		if len(parityOut[p]) != width {
			return ErrShardTooSmall
		}
		clear(parityOut[p])
	}
	for i := 0; i < d; i++ {
		stripe := i % pCount
		xorInto(parityOut[stripe], dataShards[i])
	}
	return nil
}

// Recover repairs missing data shards in-place using interleaved striped XOR parity shards.
// All shards in dataShards and parityShards must share the exact same slice length.
// Returns (number of recovered data shards, true if all data shards are now present).
func Recover(dataShards [][]byte, present []bool, parityShards [][]byte, parityPresent []bool) (int, bool) {
	d := len(dataShards)
	pCount := len(parityShards)
	if d == 0 || len(present) != d {
		return 0, false
	}

	missingTotal := 0
	for i := 0; i < d; i++ {
		if !present[i] {
			missingTotal++
		}
	}
	if missingTotal == 0 {
		return 0, true
	}
	if pCount == 0 || len(parityPresent) != pCount {
		return 0, false
	}

	width := len(dataShards[0])
	for i := 0; i < d; i++ {
		if len(dataShards[i]) != width {
			return 0, false
		}
	}
	for p := 0; p < pCount; p++ {
		if len(parityShards[p]) != width {
			return 0, false
		}
	}

	recovered := 0
	for p := 0; p < pCount; p++ {
		if !parityPresent[p] {
			continue
		}
		missingIdx := -1
		missingInStripe := 0
		for i := p; i < d; i += pCount {
			if !present[i] {
				missingIdx = i
				missingInStripe++
				if missingInStripe > 1 {
					break
				}
			}
		}
		if missingInStripe == 1 && missingIdx >= 0 {
			copy(dataShards[missingIdx], parityShards[p])
			for i := p; i < d; i += pCount {
				if i != missingIdx {
					xorInto(dataShards[missingIdx], dataShards[i])
				}
			}
			present[missingIdx] = true
			recovered++
			missingTotal--
		}
	}
	return recovered, missingTotal == 0
}

func xorInto(dst, src []byte) {
	// Process 8 bytes at a time for high throughput, then tail bytes.
	n := len(dst)
	i := 0
	for ; i+8 <= n; i += 8 {
		v := binary.LittleEndian.Uint64(dst[i:i+8]) ^ binary.LittleEndian.Uint64(src[i:i+8])
		binary.LittleEndian.PutUint64(dst[i:i+8], v)
	}
	for ; i < n; i++ {
		dst[i] ^= src[i]
	}
}
