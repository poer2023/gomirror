package protocol

import (
	"bytes"
	"testing"
)

func TestCipherRoundtripAndTamper(t *testing.T) {
	c, err := NewCipher("test-pairing-secret-123")
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	aad := []byte{0x01, 0x02, 0x03}
	plain := []byte("hello wireless iphone mirroring payload")

	sealed := c.SealInto(nil, ChannelVideo, 42, plain, aad)
	if bytes.Equal(sealed, plain) {
		t.Fatal("sealed payload should not equal plaintext")
	}

	opened, err := c.OpenInto(nil, ChannelVideo, 42, sealed, aad)
	if err != nil {
		t.Fatalf("OpenInto: %v", err)
	}
	if !bytes.Equal(opened, plain) {
		t.Fatalf("got %q, want %q", opened, plain)
	}

	// Wrong sequence must fail auth.
	if _, err := c.OpenInto(nil, ChannelVideo, 43, sealed, aad); err == nil {
		t.Fatal("expected auth failure on wrong sequence")
	}

	// Tampered AAD must fail auth.
	if _, err := c.OpenInto(nil, ChannelVideo, 42, sealed, []byte{0x99}); err == nil {
		t.Fatal("expected auth failure on tampered AAD")
	}
}

func TestVideoHeaderMarshalUnmarshal(t *testing.T) {
	in := VideoPacketHeader{
		Magic:        VideoHeaderMagic,
		Version:      ProtocolVersion,
		Flags:        FlagIDR | FlagHEVC | FlagFEC,
		Reserved:     0,
		FrameID:      1024,
		PacketSeq:    999999,
		FragIdx:      7,
		DataShards:   12,
		ParityShards: 2,
		PayloadLen:   1350,
		PTSUs:        16666,
	}
	var buf [VideoHeaderSize]byte
	if err := in.Marshal(buf[:]); err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	out, err := UnmarshalVideoHeader(buf[:])
	if err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if out != in {
		t.Fatalf("roundtrip mismatch: got %+v, want %+v", out, in)
	}
}

func TestFeedbackPacketMarshalUnmarshal(t *testing.T) {
	in := FeedbackPacket{
		Magic:             FeedbackHeaderMagic,
		Type:              FeedbackPLI,
		LastFrameID:       777,
		LossRateBPS:       125,
		TargetBitrateKbps: 18000,
		RTTUs:             2300,
	}
	var buf [FeedbackPacketSize]byte
	if err := in.Marshal(buf[:]); err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	out, err := UnmarshalFeedbackPacket(buf[:])
	if err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if out != in {
		t.Fatalf("roundtrip mismatch: got %+v, want %+v", out, in)
	}
}

func TestControlFrameRoundtrip(t *testing.T) {
	c, err := NewCipher("ctrl-secret")
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	var buf bytes.Buffer
	cmd := InputCmd{
		CmdID:  99,
		Type:   "tap",
		NormX:  0.5,
		NormY:  0.25,
		NodeID: "btn_send",
	}
	if err := WriteControlFrame(&buf, c, 7, MsgInput, cmd); err != nil {
		t.Fatalf("WriteControlFrame: %v", err)
	}
	msgType, raw, err := ReadControlFrame(&buf, c, 7)
	if err != nil {
		t.Fatalf("ReadControlFrame: %v", err)
	}
	if msgType != MsgInput {
		t.Fatalf("got msgType %d, want %d", msgType, MsgInput)
	}
	if !bytes.Contains(raw, []byte("btn_send")) {
		t.Fatalf("unexpected decoded payload: %s", raw)
	}
}
