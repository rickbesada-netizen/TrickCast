package main

import (
	"context"
	"log"
	"os"
	"time"

	"doubletake/internal/updater"
)

func (a *app) ended() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.notice.Ended()
}

// keepAsking asks the website now and every hour whether TrickCast is still
// offered. When it is not, whatever is running stops, and onEnd is called.
func (a *app) keepAsking(onEnd func()) {
	page := os.Getenv("TRICKCAST_STATUS") // a test's
	if page == "" {
		page = updater.StatusPage
	}
	for {
		if n, err := updater.AskNotice(context.Background(), page, a.noticeFile()); err != nil {
			log.Printf("status: %v", err)
		} else {
			a.mu.Lock()
			a.notice = n
			a.notify()
			a.mu.Unlock()
		}
		if a.ended() {
			a.stopAndWait()
			onEnd()
		}
		time.Sleep(time.Hour)
	}
}
