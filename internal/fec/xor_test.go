package fec

import (
	"bytes"
	"testing"
)

func TestInterleavedXORFECRecoverBurstLoss(t *testing.T) {
	const dataCount = 10
	const shardWidth = 64
	parityCount := ParityCount(dataCount, 0) // should be 2 for 10 shards @ 15%
	if parityCount != 2 {
		t.Fatalf("expected 2 parity shards, got %d", parityCount)
	}

	origPayloads := make([][]byte, dataCount)
	dataShards := make([][]byte, dataCount)
	for i := 0; i < dataCount; i++ {
		p := bytes.Repeat([]byte{byte('A' + i)}, 30+i)
		origPayloads[i] = p
		dataShards[i] = make([]byte, shardWidth)
		if err := WrapShard(dataShards[i], p, shardWidth); err != nil {
			t.Fatalf("WrapShard(%d): %v", i, err)
		}
	}

	parityShards := make([][]byte, parityCount)
	for p := 0; p < parityCount; p++ {
		parityShards[p] = make([]byte, shardWidth)
	}
	if err := EncodeParity(dataShards, parityShards); err != nil {
		t.Fatalf("EncodeParity: %v", err)
	}

	// Simulate 2 consecutive burst losses (indices 3 and 4, which fall on stripes 1 and 0).
	recvData := make([][]byte, dataCount)
	present := make([]bool, dataCount)
	for i := 0; i < dataCount; i++ {
		recvData[i] = make([]byte, shardWidth)
		if i == 3 || i == 4 {
			present[i] = false
			continue
		}
		copy(recvData[i], dataShards[i])
		present[i] = true
	}
	parityPresent := []bool{true, true}

	recovered, ok := Recover(recvData, present, parityShards, parityPresent)
	if !ok || recovered != 2 {
		t.Fatalf("Recover failed: recovered=%d ok=%v", recovered, ok)
	}

	for i := 0; i < dataCount; i++ {
		got, err := UnwrapShard(recvData[i])
		if err != nil {
			t.Fatalf("UnwrapShard(%d): %v", i, err)
		}
		if !bytes.Equal(got, origPayloads[i]) {
			t.Fatalf("shard %d mismatch", i)
		}
	}
}

func TestRecoverFailsWhenTwoMissingInSameStripe(t *testing.T) {
	const dataCount = 6
	const parityCount = 2
	const shardWidth = 32

	dataShards := make([][]byte, dataCount)
	for i := 0; i < dataCount; i++ {
		dataShards[i] = make([]byte, shardWidth)
		_ = WrapShard(dataShards[i], []byte{byte(i), 1, 2, 3}, shardWidth)
	}
	parityShards := make([][]byte, parityCount)
	for p := 0; p < parityCount; p++ {
		parityShards[p] = make([]byte, shardWidth)
	}
	if err := EncodeParity(dataShards, parityShards); err != nil {
		t.Fatalf("EncodeParity: %v", err)
	}

	// Missing shards 0 and 2 are both in stripe 0 -> unrecoverable.
	present := []bool{false, true, false, true, true, true}
	clear(dataShards[0])
	clear(dataShards[2])
	parityPresent := []bool{true, true}

	_, ok := Recover(dataShards, present, parityShards, parityPresent)
	if ok {
		t.Fatal("expected Recover to fail when two shards in the same stripe are missing")
	}
}
