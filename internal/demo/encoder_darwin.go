//go:build darwin

package demo

import (
	"gomirror/internal/platform/darwin"
)

type videoEncoder interface {
	EncodeFrame(frameNum uint32, wifiOn bool, like1, like2 int, msg string, forceIDR bool)
	Close()
}

func newPlatformEncoder(w, h, fps int, useHEVC bool, onNALU func([]byte, bool, bool, uint32)) videoEncoder {
	return darwin.NewDemoEncoder(w, h, fps, useHEVC, onNALU)
}
