package ios

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"gomirror/internal/pipeline"
	"gomirror/internal/protocol"
)

// SessionConfig configures the wireless dual-plane session.
type SessionConfig struct {
	Host        string // iPhone LAN/Tailscale IP (if empty, mDNS discovery is attempted)
	VideoPort   int    // Local UDP port to listen on for incoming video packets (default 5000)
	ControlPort int    // Remote TCP port on iPhone ControlRunner (default 5001)
	Secret      string // Shared pairing secret for ChaCha20-Poly1305
}

// SessionStats exposes live telemetry for UI overlay and CLI logging.
type SessionStats struct {
	Connected       bool
	DeviceName      string
	Codec           string
	FPS             float64
	BitrateKbps     float64
	ControlRTTUs    uint64
	FramesCompleted uint64
	FramesDropped   uint64
	FECRecovered    uint64
	PLISent         uint64
}

// Session manages the UDP video receiver + feedback sender and TCP control + AX sync client.
type Session struct {
	cfg        SessionConfig
	cipher     *protocol.Cipher
	reasm      *pipeline.Reassembler
	axStore    *pipeline.AXStore
	onVideo    func(frame *pipeline.CompletedFrame)
	onHello    func(hello protocol.HelloMsg)

	udpConn    *net.UDPConn
	peerUDPMu  sync.RWMutex
	peerUDP    *net.UDPAddr

	ctrlMu     sync.Mutex
	ctrlConn   net.Conn
	ctrlTxSeq  atomic.Uint64
	cmdIDSeq   atomic.Uint64
	fbSeq      atomic.Uint64

	connected  atomic.Bool
	deviceName atomic.Value // string
	codec      atomic.Value // string
	rttUs      atomic.Uint64
	pliSent    atomic.Uint64
	lastPLINs  atomic.Int64

	pendingMu sync.Mutex
	pending   map[uint64]int64 // cmdID -> sendTimeNs
}

// NewSession creates a wireless Session wired to axStore and video frame handler.
func NewSession(cfg SessionConfig, axStore *pipeline.AXStore, onVideo func(*pipeline.CompletedFrame), onHello func(protocol.HelloMsg)) (*Session, error) {
	if cfg.VideoPort == 0 {
		cfg.VideoPort = 5000
	}
	if cfg.ControlPort == 0 {
		cfg.ControlPort = 5001
	}
	cipher, err := protocol.NewCipher(cfg.Secret)
	if err != nil {
		return nil, err
	}
	s := &Session{
		cfg:     cfg,
		cipher:  cipher,
		reasm:   pipeline.NewReassembler(),
		axStore: axStore,
		onVideo: onVideo,
		onHello: onHello,
		pending: make(map[uint64]int64),
	}
	s.deviceName.Store("iPhone (waiting...)")
	s.codec.Store("hevc")
	return s, nil
}

// Start opens the UDP video listener and starts background control/ping loops until ctx is canceled.
func (s *Session) Start(ctx context.Context) error {
	addr := &net.UDPAddr{IP: net.IPv4zero, Port: s.cfg.VideoPort}
	udpConn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return fmt.Errorf("listen UDP :%d: %w", s.cfg.VideoPort, err)
	}
	// Large socket receive buffer absorbs Wi-Fi micro-bursts without kernel drops.
	_ = udpConn.SetReadBuffer(4 << 20)
	s.udpConn = udpConn

	go s.videoRecvLoop(ctx)
	go s.controlLoop(ctx)
	go func() {
		<-ctx.Done()
		_ = udpConn.Close()
		s.ctrlMu.Lock()
		if s.ctrlConn != nil {
			_ = s.ctrlConn.Close()
		}
		s.ctrlMu.Unlock()
	}()
	return nil
}

func (s *Session) videoRecvLoop(ctx context.Context) {
	pktBuf := make([]byte, 2048)
	plainBuf := make([]byte, 0, 2048)
	var lastFrameID uint32

	for {
		if ctx.Err() != nil {
			return
		}
		n, src, err := s.udpConn.ReadFromUDP(pktBuf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		if n < protocol.VideoHeaderSize {
			continue
		}
		hdr, err := protocol.UnmarshalVideoHeader(pktBuf[:protocol.VideoHeaderSize])
		if err != nil {
			continue
		}
		s.peerUDPMu.Lock()
		s.peerUDP = src
		s.peerUDPMu.Unlock()

		var payload []byte
		if s.cipher.Enabled() {
			plainBuf, err = s.cipher.OpenInto(plainBuf, protocol.ChannelVideo, uint64(hdr.PacketSeq), pktBuf[protocol.VideoHeaderSize:n], pktBuf[:protocol.VideoHeaderSize])
			if err != nil {
				continue
			}
			payload = plainBuf
		} else {
			payload = pktBuf[protocol.VideoHeaderSize:n]
		}

		lastFrameID = hdr.FrameID
		cf, needPLI := s.reasm.PushPacket(hdr, payload)
		if needPLI {
			s.sendPLI(lastFrameID)
		}
		if cf != nil && s.onVideo != nil {
			s.onVideo(cf)
		}
	}
}

func (s *Session) sendPLI(lastFrameID uint32) {
	now := time.Now().UnixNano()
	prev := s.lastPLINs.Load()
	// Coalesce PLIs to at most 1 per 150ms to avoid IDR storms on noisy RF links.
	if now-prev < int64(150*time.Millisecond) {
		return
	}
	if !s.lastPLINs.CompareAndSwap(prev, now) {
		return
	}
	s.sendFeedback(protocol.FeedbackPacket{
		Magic:       protocol.FeedbackHeaderMagic,
		Type:        protocol.FeedbackPLI,
		LastFrameID: lastFrameID,
		RTTUs:       uint32(s.rttUs.Load()),
	})
	s.pliSent.Add(1)
}

func (s *Session) sendFeedback(fb protocol.FeedbackPacket) {
	s.peerUDPMu.RLock()
	peer := s.peerUDP
	s.peerUDPMu.RUnlock()
	if peer == nil || s.udpConn == nil {
		return
	}
	var hdr [protocol.FeedbackPacketSize]byte
	if err := fb.Marshal(hdr[:]); err != nil {
		return
	}
	if !s.cipher.Enabled() {
		_, _ = s.udpConn.WriteToUDP(hdr[:], peer)
		return
	}
	seq := s.fbSeq.Add(1)
	var out [8 + protocol.FeedbackPacketSize + protocol.TagSize]byte
	// Unencrypted 8-byte seq prefix so the iOS receiver knows the AEAD nonce seq for feedback.
	out[0] = byte(seq >> 56)
	out[1] = byte(seq >> 48)
	out[2] = byte(seq >> 40)
	out[3] = byte(seq >> 32)
	out[4] = byte(seq >> 24)
	out[5] = byte(seq >> 16)
	out[6] = byte(seq >> 8)
	out[7] = byte(seq)
	sealed := s.cipher.SealInto(out[8:8], protocol.ChannelFeedback, seq, hdr[:], out[:8])
	_, _ = s.udpConn.WriteToUDP(out[:8+len(sealed)], peer)
}

func (s *Session) controlLoop(ctx context.Context) {
	backoff := 250 * time.Millisecond
	for ctx.Err() == nil {
		host := s.cfg.Host
		port := s.cfg.ControlPort
		if host == "" {
			devs, err := DiscoverLAN(ctx, 2*time.Second)
			if err == nil && len(devs) > 0 {
				host = devs[0].Host
				if devs[0].Port > 0 {
					port = devs[0].Port
				}
				log.Printf("[session] discovered %s at %s:%d via mDNS", devs[0].Name, host, port)
			} else {
				select {
				case <-ctx.Done():
					return
				case <-time.After(1 * time.Second):
				}
				continue
			}
		}

		dialer := net.Dialer{Timeout: 3 * time.Second}
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, fmt.Sprintf("%d", port)))
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 3*time.Second {
				backoff *= 2
			}
			continue
		}

		backoff = 250 * time.Millisecond
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			_ = tc.SetKeepAlive(true)
			_ = tc.SetKeepAlivePeriod(5 * time.Second)
		}
		s.runControlConn(ctx, conn)
	}
}

func (s *Session) runControlConn(ctx context.Context, conn net.Conn) {
	s.ctrlMu.Lock()
	s.ctrlConn = conn
	s.ctrlTxSeq.Store(0)
	s.ctrlMu.Unlock()
	s.connected.Store(true)

	defer func() {
		s.connected.Store(false)
		s.ctrlMu.Lock()
		if s.ctrlConn == conn {
			s.ctrlConn = nil
		}
		s.ctrlMu.Unlock()
		_ = conn.Close()
	}()

	pingStop := make(chan struct{})
	defer close(pingStop)
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		var pingSeq uint64
		for {
			select {
			case <-ctx.Done():
				return
			case <-pingStop:
				return
			case <-ticker.C:
				pingSeq++
				_ = s.sendControl(protocol.MsgPing, protocol.PingMsg{
					Seq:         pingSeq,
					TimestampUs: time.Now().UnixMicro(),
				})
			}
		}
	}()

	var rxSeq uint64
	for ctx.Err() == nil {
		rxSeq++
		msgType, raw, err := protocol.ReadControlFrame(conn, s.cipher, rxSeq)
		if err != nil {
			return
		}
		switch msgType {
		case protocol.MsgHello:
			var h protocol.HelloMsg
			if json.Unmarshal(raw, &h) == nil {
				if h.DeviceName != "" {
					s.deviceName.Store(h.DeviceName)
				}
				if h.Codec != "" {
					s.codec.Store(h.Codec)
				}
				if s.onHello != nil {
					s.onHello(h)
				}
			}
		case protocol.MsgAXFull:
			var full protocol.AXFullMsg
			if json.Unmarshal(raw, &full) == nil {
				s.axStore.ApplyFull(full)
			}
		case protocol.MsgAXDiff:
			var diff protocol.AXDiffMsg
			if json.Unmarshal(raw, &diff) == nil {
				s.axStore.ApplyDiff(diff)
			}
		case protocol.MsgAck:
			var ack protocol.AckMsg
			if json.Unmarshal(raw, &ack) == nil {
				s.pendingMu.Lock()
				sentNs, ok := s.pending[ack.CmdID]
				if ok {
					delete(s.pending, ack.CmdID)
				}
				s.pendingMu.Unlock()
				if ok {
					rtt := uint64((time.Now().UnixNano() - sentNs) / 1000)
					s.rttUs.Store(rtt)
				} else if ack.LatencyUs > 0 {
					s.rttUs.Store(ack.LatencyUs)
				}
			}
		case protocol.MsgPong:
			var pong protocol.PingMsg
			if json.Unmarshal(raw, &pong) == nil && pong.TimestampUs > 0 {
				rtt := time.Now().UnixMicro() - pong.TimestampUs
				if rtt >= 0 {
					s.rttUs.Store(uint64(rtt))
				}
			}
		}
	}
}

func (s *Session) sendControl(msgType uint8, payload any) error {
	s.ctrlMu.Lock()
	defer s.ctrlMu.Unlock()
	if s.ctrlConn == nil {
		return errors.New("control channel not connected")
	}
	seq := s.ctrlTxSeq.Add(1)
	_ = s.ctrlConn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	return protocol.WriteControlFrame(s.ctrlConn, s.cipher, seq, msgType, payload)
}

// SendInput dispatches an InputCmd over the TCP_NODELAY wireless control channel.
func (s *Session) SendInput(cmd protocol.InputCmd) error {
	cmd.CmdID = s.cmdIDSeq.Add(1)
	s.pendingMu.Lock()
	s.pending[cmd.CmdID] = time.Now().UnixNano()
	s.pendingMu.Unlock()
	return s.sendControl(protocol.MsgInput, cmd)
}

// SnapshotStats returns a consistent view of current streaming and control counters.
func (s *Session) SnapshotStats(fps, bitrateKbps float64) SessionStats {
	dn, _ := s.deviceName.Load().(string)
	cd, _ := s.codec.Load().(string)
	return SessionStats{
		Connected:       s.connected.Load(),
		DeviceName:      dn,
		Codec:           cd,
		FPS:             fps,
		BitrateKbps:     bitrateKbps,
		ControlRTTUs:    s.rttUs.Load(),
		FramesCompleted: s.reasm.Stats.FramesCompleted.Load(),
		FramesDropped:   s.reasm.Stats.FramesDropped.Load(),
		FECRecovered:    s.reasm.Stats.FECRecovered.Load(),
		PLISent:         s.pliSent.Load(),
	}
}

// Reassembler exposes the underlying packet reassembler (also for stats inspection).
func (s *Session) Reassembler() *pipeline.Reassembler {
	return s.reasm
}
