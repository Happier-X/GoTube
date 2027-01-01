package main

import (
	"context"
	"testing"
)

func TestWindowsPreloadNetworkHint(t *testing.T) {
	for _, tc := range []struct {
		name string
		hint preloadNetworkHint
		want bool
	}{
		{"unrestricted", preloadNetworkHint{level: 3, cost: 1}, true},
		{"unknown cost", preloadNetworkHint{level: 3}, false},
		{"fixed", preloadNetworkHint{level: 3, cost: 2}, false},
		{"variable", preloadNetworkHint{level: 3, cost: 3}, false},
		{"unknown level", preloadNetworkHint{cost: 1}, false},
		{"offline", preloadNetworkHint{level: 1, cost: 1}, false},
		{"local", preloadNetworkHint{level: 2, cost: 1}, false},
		{"constrained", preloadNetworkHint{level: 4, cost: 1}, false},
		{"approaching limit", preloadNetworkHint{level: 3, cost: 1, approachingLimit: 1}, false},
		{"over limit", preloadNetworkHint{level: 3, cost: 1, overLimit: 1}, false},
		{"roaming", preloadNetworkHint{level: 3, cost: 1, roaming: 1}, false},
	} {
		if got := tc.hint.allowsPreload(); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestWindowsPreloadCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if desktopPreloadAllowed(ctx) {
		t.Fatal("allowed preload after cancellation")
	}
}
