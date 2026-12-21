//go:build !windows

package main

import (
	"errors"
	"log"
)

func tellUser(text string) { log.Print(text) }
func openWindow(string, string) error {
	return errors.New("set TRICKCAST_NO_WINDOW and open the printed address")
}
func pickFile() (string, bool) { return "", false }
