//go:build !darwin

package demo

import "time"

type videoEncoder interface {
	EncodeFrame(frameNum uint32, wifiOn bool, like1, like2 int, msg string, forceIDR bool)
	Close()
}

type stubEncoder struct {
	fps    int
	onNALU func([]byte, bool, bool, uint32)
}

func newPlatformEncoder(_, _, fps int, _ bool, onNALU func([]byte, bool, bool, uint32)) videoEncoder {
	return &stubEncoder{fps: fps, onNALU: onNALU}
}

func (s *stubEncoder) EncodeFrame(frameNum uint32, _ bool, _, _ int, _ string, forceIDR bool) {
	// Minimal Annex-B H.264 SPS/PPS/IDR placeholder for non-macOS headless loopback tests.
	if s.onNALU != nil {
		isIDR := forceIDR || frameNum%uint32(s.fps) == 0
		pts := uint32(time.Duration(frameNum) * time.Second / time.Duration(s.fps) / time.Microsecond)
		s.onNALU([]byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x21}, false, isIDR, pts)
	}
}

func (s *stubEncoder) Close() {}
