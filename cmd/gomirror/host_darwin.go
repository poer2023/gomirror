//go:build darwin

package main

import (
	"gomirror/internal/platform"
	"gomirror/internal/platform/darwin"
)

func newNativeHost(cfg platform.HostConfig, cbs platform.Callbacks) platform.Host {
	return darwin.NewHost(cfg, cbs)
}
