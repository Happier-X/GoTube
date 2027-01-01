package main

import (
	"context"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getNetworkConnectivityHint = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetNetworkConnectivityHint")

// NL_NETWORK_CONNECTIVITY_HINT (nldef.h) uses two enums and three BOOLEANs.
type preloadNetworkHint struct {
	level, cost                          uint32
	approachingLimit, overLimit, roaming byte
}

func (h preloadNetworkHint) allowsPreload() bool {
	const (
		internetAccess = 3 // NetworkConnectivityLevelHintInternetAccess
		unrestricted   = 1 // NetworkConnectivityCostHintUnrestricted
	)
	return h.level == internetAccess && h.cost == unrestricted &&
		h.approachingLimit == 0 && h.overLimit == 0 && h.roaming == 0
}

func desktopPreloadAllowed(ctx context.Context) bool {
	if ctx.Err() != nil || getNetworkConnectivityHint.Find() != nil {
		return false
	}
	var hint preloadNetworkHint
	status, _, _ := getNetworkConnectivityHint.Call(uintptr(unsafe.Pointer(&hint)))
	return status == 0 && ctx.Err() == nil && hint.allowsPreload()
}
