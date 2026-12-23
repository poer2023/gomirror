//go:build windows

package main

import (
	"gomirror/internal/platform"
	"gomirror/internal/platform/windows"
)

func newNativeHost(cfg platform.HostConfig, cbs platform.Callbacks) platform.Host {
	return windows.NewHost(cfg, cbs)
}
