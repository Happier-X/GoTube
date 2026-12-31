// Ported from MyDouyin ce63a428cf4f (Apache-2.0). GoTube adapted internal imports. See ../NOTICE.
//go:build darwin && !ios

package netproxy

import (
	"context"
	"os/exec"
	"time"
)

func readSystemProxies() systemProxies {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return systemProxies{}
	}
	return ParseScutil(string(out))
}
