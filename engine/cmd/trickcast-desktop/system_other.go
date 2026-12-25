//go:build !windows

package main

import (
	"errors"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

func tellUser(text string) {
	log.Print(text)
	if runtime.GOOS == "darwin" {
		_ = exec.Command("osascript", "-e", "on run a", "-e", `display alert "TrickCast" message (item 1 of a)`, "-e", "end run", text).Run()
		return
	}
	if exec.Command("zenity", "--error", "--title=TrickCast", "--text="+text).Run() != nil {
		_ = exec.Command("notify-send", "TrickCast", text).Run()
	}
}

// openWindow shows address in a window of its own if a Chrome-like browser is
// there, or else in the usual browser.
func openWindow(address, profile string) error {
	options := []string{"--app=" + address, "--user-data-dir=" + profile, "--window-size=520,900", "--no-first-run", "--no-default-browser-check", "--disable-extensions", "--disable-sync"}
	if runtime.GOOS == "darwin" {
		for _, name := range []string{"Google Chrome", "Microsoft Edge", "Brave Browser", "Chromium"} {
			program := "/Applications/" + name + ".app/Contents/MacOS/" + name
			if _, err := os.Stat(program); err == nil && start(program, options...) == nil {
				return nil
			}
		}
		return exec.Command("open", address).Run()
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "brave-browser"} {
		if program, err := exec.LookPath(name); err == nil && start(program, options...) == nil {
			return nil
		}
	}
	if err := exec.Command("xdg-open", address).Run(); err != nil {
		return errors.New("no web browser was found")
	}
	return nil
}

func start(program string, arguments ...string) error {
	c := exec.Command(program, arguments...)
	if err := c.Start(); err != nil {
		return err
	}
	go func() { _ = c.Wait() }()
	return nil
}

func pickFile() (string, bool) {
	try := func(program string, arguments ...string) (string, bool) {
		out, err := exec.Command(program, arguments...).Output()
		path := strings.TrimRight(string(out), "\n")
		return path, err == nil && path != ""
	}
	if runtime.GOOS == "darwin" {
		return try("osascript", "-e", `POSIX path of (choose file with prompt "Play on the TV")`)
	}
	if _, err := exec.LookPath("zenity"); err == nil {
		return try("zenity", "--file-selection", "--title=Play on the TV")
	}
	return try("kdialog", "--getopenfilename", ".")
}
