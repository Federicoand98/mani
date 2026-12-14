package main

import (
	"bufio"
	"os"
	"syscall"
	"unsafe"
)

// launchedByDoubleClick reports whether mani owns its console alone: Explorer
// gives a double-clicked exe a fresh console, a terminal shares its own.
func launchedByDoubleClick() bool {
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleProcessList")
	var pids [2]uint32
	n, _, _ := proc.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	return n == 1
}

// waitForEnter keeps a double-clicked console open so its error stays readable.
func waitForEnter() {
	os.Stderr.WriteString("\nPress Enter to close.\n")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}
