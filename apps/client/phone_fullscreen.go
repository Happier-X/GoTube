package main

import (
	"context"
	"runtime"
	"time"

	"github.com/egoist/mygo"
)

// Zero keeps the current orientation until the new decoder reports a size.
func phoneVideoShape(width, height int) int {
	if width <= 0 || height <= 0 {
		return 0
	}
	if float64(width)/float64(height) > 1.05 {
		return 1
	}
	return -1
}

// UI-thread sequence spans sign-ins. Native calls may arrive out of order,
// including the final exit after the signed-in context has been cancelled.
var fullscreenRevision int64

func (a *app) syncPhoneFullscreen(enabled bool) {
	if runtime.GOOS != "android" {
		return
	}
	shape := 0
	if a.pip != nil {
		shape = a.pip.shape
	}
	fullscreenRevision++
	args := map[string]any{"revision": fullscreenRevision, "enabled": enabled, "shape": shape}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_ = mygo.Native(moonAndroidPlugin).Call(ctx, "videoFullscreen", args, nil)
	}()
}
