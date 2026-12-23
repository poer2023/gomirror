package demo

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"gomirror/internal/fec"
	"gomirror/internal/protocol"
)

// Simulator runs an in-process wireless iPhone loopback endpoint over localhost UDP+FEC+ChaCha20
// and TCP control, enabling full end-to-end verification of VideoToolbox + Metal + agent-desktop.
type Simulator struct {
	videoPort   int
	controlPort int
	fps         int
	useHEVC     bool
	cipher      *protocol.Cipher

	mu        sync.Mutex
	wifiOn    bool
	message   string
	like1     int
	like2     int
	activeTab string
	sentCount int
	revision  uint64
	ctrlConns map[net.Conn]struct{}

	forceIDR atomic.Bool
	pktSeq   atomic.Uint32
}

func NewSimulator(videoPort, controlPort int, secret string) (*Simulator, error) {
	c, err := protocol.NewCipher(secret)
	if err != nil {
		return nil, err
	}
	return &Simulator{
		videoPort:   videoPort,
		controlPort: controlPort,
		fps:         60,
		useHEVC:     false, // H.264 default for widest compatibility; HEVC also supported
		cipher:      c,
		wifiOn:      true,
		message:     "",
		activeTab:   "Home",
		revision:    1,
		ctrlConns:   make(map[net.Conn]struct{}),
	}, nil
}

func (s *Simulator) Start(ctx context.Context) error {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", s.controlPort))
	if err != nil {
		return fmt.Errorf("demo control listen: %w", err)
	}
	udpConn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: s.videoPort})
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("demo video dial: %w", err)
	}
	// Listen for feedback packets (PLI) coming back on the connected UDP socket.
	go s.feedbackLoop(ctx, udpConn)

	go func() {
		<-ctx.Done()
		_ = ln.Close()
		_ = udpConn.Close()
	}()

	go s.acceptControlLoop(ctx, ln)
	go s.videoEncodeLoop(ctx, udpConn)
	log.Printf("[demo] wireless simulator started (UDP->127.0.0.1:%d, TCP=127.0.0.1:%d, 60 FPS hardware VideoToolbox)", s.videoPort, s.controlPort)
	return nil
}

func (s *Simulator) feedbackLoop(ctx context.Context, conn *net.UDPConn) {
	buf := make([]byte, 256)
	plain := make([]byte, 0, 64)
	for ctx.Err() == nil {
		_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, err := conn.Read(buf)
		if err != nil {
			continue
		}
		var raw []byte
		if s.cipher.Enabled() {
			if n < 8+protocol.FeedbackPacketSize+protocol.TagSize {
				continue
			}
			seq := uint64(buf[0])<<56 | uint64(buf[1])<<48 | uint64(buf[2])<<40 | uint64(buf[3])<<32 |
				uint64(buf[4])<<24 | uint64(buf[5])<<16 | uint64(buf[6])<<8 | uint64(buf[7])
			plain, err = s.cipher.OpenInto(plain, protocol.ChannelFeedback, seq, buf[8:n], buf[:8])
			if err != nil {
				continue
			}
			raw = plain
		} else {
			raw = buf[:n]
		}
		if fb, err := protocol.UnmarshalFeedbackPacket(raw); err == nil && fb.Type == protocol.FeedbackPLI {
			s.forceIDR.Store(true)
		}
	}
}

func (s *Simulator) videoEncodeLoop(ctx context.Context, udpConn *net.UDPConn) {
	var frameID atomic.Uint32
	pktBuf := make([]byte, 2048)
	sealedBuf := make([]byte, 0, 2048)

	enc := newPlatformEncoder(390, 844, s.fps, s.useHEVC, func(nalu []byte, isHEVC, isIDR bool, ptsUs uint32) {
		fid := frameID.Add(1)
		maxShard := protocol.DefaultMaxPayloadBytes
		d := (len(nalu) + maxShard - 1) / maxShard
		if d == 0 {
			d = 1
		}
		p := fec.ParityCount(d, 0)
		width := fec.LengthPrefixBytes + maxShard

		dataShards := make([][]byte, d)
		chunks := make([][]byte, d)
		for i := 0; i < d; i++ {
			start := i * maxShard
			end := start + maxShard
			if end > len(nalu) {
				end = len(nalu)
			}
			chunks[i] = nalu[start:end]
			dataShards[i] = make([]byte, width)
			_ = fec.WrapShard(dataShards[i], chunks[i], width)
		}
		parityShards := make([][]byte, p)
		for i := 0; i < p; i++ {
			parityShards[i] = make([]byte, width)
		}
		_ = fec.EncodeParity(dataShards, parityShards)

		var flags uint8 = protocol.FlagFEC
		if isHEVC {
			flags |= protocol.FlagHEVC
		}
		if isIDR {
			flags |= protocol.FlagIDR | protocol.FlagConfig
		}

		for i := 0; i < d+p; i++ {
			var payload []byte
			if i < d {
				payload = chunks[i]
			} else {
				payload = parityShards[i-d]
			}
			seq := s.pktSeq.Add(1)
			hdr := protocol.VideoPacketHeader{
				Magic:        protocol.VideoHeaderMagic,
				Version:      protocol.ProtocolVersion,
				Flags:        flags,
				FrameID:      fid,
				PacketSeq:    seq,
				FragIdx:      uint16(i),
				DataShards:   uint16(d),
				ParityShards: uint16(p),
				PayloadLen:   uint16(len(payload)),
				PTSUs:        ptsUs,
			}
			_ = hdr.Marshal(pktBuf[:protocol.VideoHeaderSize])
			if s.cipher.Enabled() {
				sealedBuf = s.cipher.SealInto(sealedBuf, protocol.ChannelVideo, uint64(seq), payload, pktBuf[:protocol.VideoHeaderSize])
				copy(pktBuf[protocol.VideoHeaderSize:], sealedBuf)
				_, _ = udpConn.Write(pktBuf[:protocol.VideoHeaderSize+len(sealedBuf)])
			} else {
				copy(pktBuf[protocol.VideoHeaderSize:], payload)
				_, _ = udpConn.Write(pktBuf[:protocol.VideoHeaderSize+len(payload)])
			}
		}
	})
	defer enc.Close()

	ticker := time.NewTicker(time.Second / time.Duration(s.fps))
	defer ticker.Stop()

	var frameNum uint32
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			frameNum++
			s.mu.Lock()
			wifi := s.wifiOn
			l1 := s.like1
			l2 := s.like2
			msg := s.message
			s.mu.Unlock()

			idr := s.forceIDR.Swap(false) || frameNum == 1
			enc.EncodeFrame(frameNum, wifi, l1, l2, msg, idr)
		}
	}
}

func (s *Simulator) acceptControlLoop(ctx context.Context, ln net.Listener) {
	for ctx.Err() == nil {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		go s.serveControlConn(ctx, conn)
	}
}

func (s *Simulator) serveControlConn(ctx context.Context, conn net.Conn) {
	s.mu.Lock()
	s.ctrlConns[conn] = struct{}{}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.ctrlConns, conn)
		s.mu.Unlock()
		_ = conn.Close()
	}()

	var txSeq uint64
	var txMu sync.Mutex
	sendFrame := func(msgType uint8, payload any) error {
		txMu.Lock()
		defer txMu.Unlock()
		txSeq++
		return protocol.WriteControlFrame(conn, s.cipher, txSeq, msgType, payload)
	}

	_ = sendFrame(protocol.MsgHello, protocol.HelloMsg{
		DeviceName: "iPhone 16 Pro (Wireless Demo)",
		OSVersion:  "iOS 18.4",
		ScreenW:    390,
		ScreenH:    844,
		Scale:      3.0,
		FPS:        s.fps,
		Codec:      "h264",
	})
	_ = sendFrame(protocol.MsgAXFull, s.buildAXFull())

	var rxSeq uint64
	for ctx.Err() == nil {
		rxSeq++
		msgType, raw, err := protocol.ReadControlFrame(conn, s.cipher, rxSeq)
		if err != nil {
			return
		}
		switch msgType {
		case protocol.MsgPing:
			var p protocol.PingMsg
			if json.Unmarshal(raw, &p) == nil {
				_ = sendFrame(protocol.MsgPong, p)
			}
		case protocol.MsgInput:
			var cmd protocol.InputCmd
			if json.Unmarshal(raw, &cmd) != nil {
				continue
			}
			t0 := time.Now()
			changed := s.applyInput(cmd)
			_ = sendFrame(protocol.MsgAck, protocol.AckMsg{
				CmdID:     cmd.CmdID,
				OK:        true,
				LatencyUs: uint64(time.Since(t0).Microseconds()) + 200,
			})
			if changed {
				_ = sendFrame(protocol.MsgAXFull, s.buildAXFull())
			}
		}
	}
}

func (s *Simulator) applyInput(cmd protocol.InputCmd) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	changed := false
	switch cmd.Type {
	case "ax_press", "tap":
		switch cmd.NodeID {
		case "wifi_switch":
			s.wifiOn = !s.wifiOn
			changed = true
		case "send_btn":
			s.sentCount++
			changed = true
		case "like_btn_1":
			s.like1++
			changed = true
		case "like_btn_2":
			s.like2++
			changed = true
		case "tab_home":
			s.activeTab = "Home"
			changed = true
		case "tab_settings":
			s.activeTab = "Settings"
			changed = true
		default:
			// Fallback hit-test for direct pointer clicks
			if cmd.NormY >= 0.13 && cmd.NormY <= 0.21 {
				s.wifiOn = !s.wifiOn
				changed = true
			} else if cmd.NormY >= 0.24 && cmd.NormY <= 0.31 && cmd.NormX >= 0.72 {
				s.sentCount++
				changed = true
			} else if cmd.NormY >= 0.35 && cmd.NormY <= 0.42 {
				if cmd.NormX < 0.5 {
					s.like1++
				} else {
					s.like2++
				}
				changed = true
			}
		}
	case "set_value":
		if cmd.NodeID == "msg_field" {
			s.message = cmd.Text
			changed = true
		}
	case "text":
		s.message += cmd.Text
		changed = true
	case "key":
		if cmd.Key == "backspace" && len(s.message) > 0 {
			s.message = s.message[:len(s.message)-1]
			changed = true
		} else if cmd.Key == "enter" {
			s.sentCount++
			changed = true
		}
	}
	if changed {
		s.revision++
	}
	return changed
}

func (s *Simulator) buildAXFull() protocol.AXFullMsg {
	s.mu.Lock()
	defer s.mu.Unlock()

	wifiVal := "0"
	if s.wifiOn {
		wifiVal = "1"
	}
	statusText := fmt.Sprintf("Tab: %s | Sent: %d | Likes: %d/%d", s.activeTab, s.sentCount, s.like1, s.like2)
	return protocol.AXFullMsg{
		Revision: s.revision,
		ScreenW:  390,
		ScreenH:  844,
		AppName:  "GoMirror Demo iOS",
		BundleID: "com.gomirror.demo",
		Nodes: []protocol.AXNode{
			{
				ID: "status_lbl", Role: "XCUIElementTypeStaticText",
				Label: statusText, Value: statusText,
				X: 24, Y: 70, W: 342, H: 28, Enabled: true,
			},
			{
				ID: "wifi_switch", Role: "XCUIElementTypeSwitch",
				Label: "Wi-Fi", Value: wifiVal, Identifier: "wifi_toggle",
				X: 24, Y: 110, W: 342, H: 64, Enabled: true, Selected: s.wifiOn,
				Actions: []string{"press"},
			},
			{
				ID: "msg_field", Role: "XCUIElementTypeTextField",
				Label: "Message", Value: s.message, Identifier: "message_input",
				X: 24, Y: 210, W: 250, H: 48, Enabled: true,
				Actions: []string{"set_value"},
			},
			{
				ID: "send_btn", Role: "XCUIElementTypeButton",
				Label: "Send", Identifier: "send_button",
				X: 284, Y: 210, W: 82, H: 48, Enabled: true,
				Actions: []string{"press"},
			},
			{
				ID: "like_btn_1", Role: "XCUIElementTypeButton",
				Label: "Like", Identifier: "like_button",
				X: 24, Y: 300, W: 160, H: 52, Enabled: true,
				Actions: []string{"press"},
			},
			{
				ID: "like_btn_2", Role: "XCUIElementTypeButton",
				Label: "Like", Identifier: "like_button",
				X: 206, Y: 300, W: 160, H: 52, Enabled: true,
				Actions: []string{"press"},
			},
			{
				ID: "tab_home", Role: "XCUIElementTypeTab",
				Label: "Home", Identifier: "tab_home",
				X: 24, Y: 770, W: 160, H: 48, Enabled: true, Selected: s.activeTab == "Home",
				Actions: []string{"press"},
			},
			{
				ID: "tab_settings", Role: "XCUIElementTypeTab",
				Label: "Settings", Identifier: "tab_settings",
				X: 206, Y: 770, W: 160, H: 48, Enabled: true, Selected: s.activeTab == "Settings",
				Actions: []string{"press"},
			},
		},
	}
}
