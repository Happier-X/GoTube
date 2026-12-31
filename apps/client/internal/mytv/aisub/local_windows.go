// Adapted from MyDouyin ce63a428cf4f (Apache-2.0). See ../NOTICE.
package aisub

import (
	"os/exec"
	"syscall"
)

func hideLocalCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}
