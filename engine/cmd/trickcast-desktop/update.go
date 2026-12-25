package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"doubletake/internal/updater"
)

// buildNumber is set when a build is published; without one there are no updates.
var buildNumber string

type update struct {
	Phase    string  `json:"phase"` // "", checking, none, available, downloading, restarting or failed
	Version  string  `json:"version"`
	Progress float64 `json:"progress"`
	Error    string  `json:"error"`
}

var errMoveApp = errors.New("Move TrickCast to your Applications folder, open it from there, and update again.")

func newUpdater() updater.Updater {
	u := updater.Updater{Base: updater.Published, Platform: runtime.GOOS}
	u.Build, _ = strconv.Atoi(buildNumber)
	switch runtime.GOOS {
	case "darwin":
		u.Platform = "mac"
	case "linux":
		u.Platform += "-" + runtime.GOARCH
	}
	if test := os.Getenv("TRICKCAST_UPDATES"); test != "" {
		u.Base = test
	}
	return u
}

func installed() (string, error) {
	program, err := os.Executable()
	if err == nil {
		program, err = filepath.EvalSymlinks(program)
	}
	return updater.Installed(program), err
}

func (a *app) setUpdate(u update) {
	a.mu.Lock()
	a.update = u
	a.notify()
	a.mu.Unlock()
}

// keepChecking looks for updates now and every few hours, saying nothing if it cannot.
func (a *app) keepChecking() {
	if a.updater.Build == 0 {
		return
	}
	if place, err := installed(); err == nil {
		go updater.Clean(place)
	}
	for {
		a.checkForUpdate(false)
		time.Sleep(6 * time.Hour)
	}
}

func (a *app) checkForUpdate(asked bool) {
	a.updating.Lock()
	defer a.updating.Unlock()
	if asked {
		a.setUpdate(update{Phase: "checking"})
	}
	found, err := a.updater.Check(context.Background())
	switch {
	case err != nil:
		log.Printf("update: %v", err)
		if asked {
			a.setUpdate(update{Phase: "failed", Error: "Could not check for updates. Is this computer online?"})
		}
	case found == nil:
		a.setUpdate(update{Phase: "none"})
	default:
		a.release = found
		a.setUpdate(update{Phase: "available", Version: found.Version})
	}
}

func (a *app) installUpdate() {
	if !a.updating.TryLock() {
		return
	}
	defer a.updating.Unlock()
	if a.release == nil {
		return
	}
	version := a.release.Version
	fail := func(err error) {
		log.Printf("update: %v", err)
		a.setUpdate(update{Phase: "failed", Version: version, Error: err.Error()})
	}
	place, err := installed()
	if err != nil {
		fail(err)
		return
	}
	a.setUpdate(update{Phase: "downloading", Version: version})
	err = a.updater.Install(context.Background(), a.release, place, func(p float64) {
		a.setUpdate(update{Phase: "downloading", Version: version, Progress: p})
	})
	if err != nil {
		if strings.Contains(place, "/AppTranslocation/") { // macOS runs a freshly downloaded app from a hidden copy
			err = errMoveApp
		}
		fail(err)
		return
	}
	a.release = nil
	a.setUpdate(update{Phase: "restarting", Version: version})
	time.Sleep(300 * time.Millisecond) // for the window to show it
	a.restart <- struct{}{}
}

// startAgain opens the program now in this one's place, at the same address so
// that the open window carries on with it.
func startAgain(host, token string) error {
	program, err := os.Executable() // still the old path, which is what is wanted
	if err != nil {
		return err
	}
	program = strings.TrimSuffix(program, ".old")
	program = strings.Replace(program, ".app.old/", ".app/", 1)
	next := exec.Command(program)
	next.Env = append(os.Environ(), "TRICKCAST_CARRY_ON="+host+"/"+token)
	return next.Start()
}
