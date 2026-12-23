package protocol

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
)

const (
	MaxControlFrameSize = 4 * 1024 * 1024 // 4 MiB

	MsgHello  uint8 = 0x01
	MsgAXFull uint8 = 0x02
	MsgAXDiff uint8 = 0x03
	MsgInput  uint8 = 0x10
	MsgAck    uint8 = 0x11
	MsgPing   uint8 = 0x20
	MsgPong   uint8 = 0x21
)

var ErrFrameTooLarge = errors.New("protocol: control frame exceeds maximum size")

// HelloMsg is exchanged upon TCP control connection establishment.
type HelloMsg struct {
	DeviceName string  `json:"device_name"`
	OSVersion  string  `json:"os_version"`
	ScreenW    float64 `json:"screen_w"`
	ScreenH    float64 `json:"screen_h"`
	Scale      float64 `json:"scale"`
	FPS        int     `json:"fps"`
	Codec      string  `json:"codec"` // "hevc" or "h264"
}

// AXNode represents a single iOS accessibility element in point coordinates (top-left origin).
type AXNode struct {
	ID         string   `json:"id"`
	ParentID   string   `json:"parent_id,omitempty"`
	Role       string   `json:"role"`
	Label      string   `json:"label,omitempty"`
	Value      string   `json:"value,omitempty"`
	Identifier string   `json:"identifier,omitempty"`
	X          float64  `json:"x"`
	Y          float64  `json:"y"`
	W          float64  `json:"w"`
	H          float64  `json:"h"`
	Enabled    bool     `json:"enabled"`
	Selected   bool     `json:"selected,omitempty"`
	Actions    []string `json:"actions,omitempty"`
}

// AXFullMsg carries a complete snapshot of the active iOS UI accessibility tree.
type AXFullMsg struct {
	Revision uint64   `json:"revision"`
	ScreenW  float64  `json:"screen_w"`
	ScreenH  float64  `json:"screen_h"`
	AppName  string   `json:"app_name,omitempty"`
	BundleID string   `json:"bundle_id,omitempty"`
	Nodes    []AXNode `json:"nodes"`
}

// AXDiffMsg carries incremental updates relative to BaseRevision.
type AXDiffMsg struct {
	BaseRevision uint64   `json:"base_revision"`
	Revision     uint64   `json:"revision"`
	ScreenW      float64  `json:"screen_w,omitempty"`
	ScreenH      float64  `json:"screen_h,omitempty"`
	Upserted     []AXNode `json:"upserted,omitempty"`
	RemovedIDs   []string `json:"removed_ids,omitempty"`
	OrderedIDs   []string `json:"ordered_ids,omitempty"`
}

// InputCmd sends a touch, gesture, text, hardware key, or semantic AX action to the iPhone.
type InputCmd struct {
	CmdID      uint64  `json:"cmd_id"`
	Type       string  `json:"type"` // tap, double_tap, long_press, drag, swipe, scroll, text, set_value, ax_press, key, home, volume_up, volume_down
	NodeID     string  `json:"node_id,omitempty"`
	NormX      float64 `json:"norm_x,omitempty"`
	NormY      float64 `json:"norm_y,omitempty"`
	EndNormX   float64 `json:"end_norm_x,omitempty"`
	EndNormY   float64 `json:"end_norm_y,omitempty"`
	DeltaX     float64 `json:"delta_x,omitempty"`
	DeltaY     float64 `json:"delta_y,omitempty"`
	DurationMs int     `json:"duration_ms,omitempty"`
	Text       string  `json:"text,omitempty"`
	Key        string  `json:"key,omitempty"`
}

// AckMsg confirms execution of an InputCmd and reports device-side execution latency.
type AckMsg struct {
	CmdID     uint64 `json:"cmd_id"`
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty"`
	LatencyUs uint64 `json:"latency_us,omitempty"`
}

// PingMsg / PongMsg measure TCP control channel RTT.
type PingMsg struct {
	Seq         uint64 `json:"seq"`
	TimestampUs int64  `json:"timestamp_us"`
}

// WriteControlFrame writes [4B uint32 payloadLen][1B MsgType][payload] to w.
// When cipher is enabled, payload is sealed with channel=ChannelControl and seq=frameSeq.
func WriteControlFrame(w io.Writer, c *Cipher, frameSeq uint64, msgType uint8, payload any) error {
	var raw []byte
	switch v := payload.(type) {
	case []byte:
		raw = v
	case nil:
		raw = nil
	default:
		var err error
		raw, err = json.Marshal(v)
		if err != nil {
			return err
		}
	}

	body := raw
	if c != nil && c.Enabled() {
		var aad [1]byte
		aad[0] = msgType
		body = c.SealInto(nil, ChannelControl, frameSeq, raw, aad[:])
	}

	frameLen := 1 + len(body)
	if frameLen > MaxControlFrameSize {
		return ErrFrameTooLarge
	}

	hdr := [5]byte{}
	binary.BigEndian.PutUint32(hdr[0:4], uint32(frameLen))
	hdr[4] = msgType
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(body) > 0 {
		if _, err := w.Write(body); err != nil {
			return err
		}
	}
	return nil
}

// ReadControlFrame reads one [4B uint32 frameLen][1B MsgType][payload] frame from r.
func ReadControlFrame(r io.Reader, c *Cipher, frameSeq uint64) (uint8, []byte, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return 0, nil, err
	}
	frameLen := binary.BigEndian.Uint32(lenBuf[:])
	if frameLen == 0 || frameLen > MaxControlFrameSize {
		return 0, nil, ErrFrameTooLarge
	}
	buf := make([]byte, frameLen)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	msgType := buf[0]
	body := buf[1:]
	if c != nil && c.Enabled() {
		var aad [1]byte
		aad[0] = msgType
		plain, err := c.OpenInto(nil, ChannelControl, frameSeq, body, aad[:])
		if err != nil {
			return 0, nil, err
		}
		return msgType, plain, nil
	}
	return msgType, body, nil
}
