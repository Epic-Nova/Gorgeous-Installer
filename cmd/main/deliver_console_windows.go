package main

import (
	"os"

	"golang.org/x/sys/windows"
)

func init() {
	// Published builds use the GUI subsystem. Reconnect missing handles only
	// when the deliver subcommand was invoked from an existing console.
	attachDeliveryConsole = func() {
		if _, err := os.Stdin.Stat(); err == nil {
			if _, err := os.Stdout.Stat(); err == nil {
				return
			}
		}
		attach := windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")
		ok, _, _ := attach.Call(uintptr(^uint32(0))) // ATTACH_PARENT_PROCESS
		if ok == 0 {
			return
		}
		reconnect := func(file **os.File, device string) {
			if _, err := (*file).Stat(); err == nil {
				return
			}
			if stream, err := os.OpenFile(device, os.O_RDWR, 0); err == nil {
				*file = stream
			}
		}
		reconnect(&os.Stdin, "CONIN$")
		reconnect(&os.Stdout, "CONOUT$")
		reconnect(&os.Stderr, "CONOUT$")
	}
}
