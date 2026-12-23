//go:build !darwin && !windows

package main

import (
	"gomirror/internal/platform"
)

func newNativeHost(_ platform.HostConfig, cbs platform.Callbacks) platform.Host {
	return platform.NewHeadlessHost(cbs.OnClose)
}
