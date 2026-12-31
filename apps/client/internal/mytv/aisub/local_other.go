// Adapted from MyDouyin ce63a428cf4f (Apache-2.0). See ../NOTICE.
//go:build !windows

package aisub

import "os/exec"

func hideLocalCommand(*exec.Cmd) {}
