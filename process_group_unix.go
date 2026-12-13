//go:build !windows

package main

import "syscall"

func adoptProcessGroup() {
	_ = syscall.Setpgid(0, 0)
}
