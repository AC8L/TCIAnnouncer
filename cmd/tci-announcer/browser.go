package main

import (
	"os"
	"os/exec"
	"runtime"
)

// openBrowser shows url in the default browser. Where there is no way to (a
// Linux machine without a desktop) it does nothing.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "linux":
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return nil
		}
		cmd = exec.Command("xdg-open", url)
	default:
		return nil
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() // collect the child when it ends
	return nil
}
