//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

func detach(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000200} } // CREATE_NEW_PROCESS_GROUP
