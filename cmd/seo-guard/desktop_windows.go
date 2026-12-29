package main

import (
	"fmt"
	"syscall"
	"unsafe"
)

func desktopOpener() func(string) error {
	// A shell shares its console with the child. Redirected IO, headless
	// processes and inconclusive detection all keep normal CLI behavior.
	var mode uint32
	for _, handle := range []syscall.Handle{syscall.Stdin, syscall.Stdout, syscall.Stderr} {
		if syscall.GetConsoleMode(handle, &mode) != nil {
			return nil
		}
	}
	list := syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleProcessList")
	if list.Find() != nil {
		return nil
	}
	var ids [2]uint32
	n, _, _ := list.Call(uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)))
	if n != 1 {
		return nil
	}
	return openReport
}

// Pass the freshly generated file directly to the registered HTML handler.
func openReport(path string) error {
	file, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	open := syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")
	if err := open.Find(); err != nil {
		return err
	}
	result, _, _ := open.Call(0, 0, uintptr(unsafe.Pointer(file)), 0, 0, 1)
	if result <= 32 {
		return fmt.Errorf("cannot open %s (ShellExecuteW code %d)", path, result)
	}
	return nil
}
