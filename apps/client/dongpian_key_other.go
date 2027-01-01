//go:build !android && !windows

package main

import "context"

func dpProtect(context.Context, string, []byte, bool) ([]byte, error) {
	return nil, errDPStorage
}
