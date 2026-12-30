// trickcast-desktop is TrickCast for computers. On Windows it shows the screen on
// Chromecast, Apple TV and AirPlay TVs, or in a browser; everywhere it plays files
// on Chromecasts and is a remote for TVs. Its window is a page it
// serves to this computer only.
package main

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"doubletake/internal/remote"
)

//go:embed window.html
var window []byte

// How long after the window closes the app does too, casting or not.
const closeAfter = 5 * time.Second

func main() {
	folder := dataFolder()
	if file, err := os.Create(filepath.Join(folder, "log.txt")); err == nil {
		log.SetOutput(file)
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		log.Fatal(err)
	}
	token := hex.EncodeToString(raw)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	// After an update, take over the address and so the window of the one before.
	carryOn := false
	if before, was, ok := strings.Cut(os.Getenv("TRICKCAST_CARRY_ON"), "/"); ok && err == nil {
		for range 40 {
			if taken, err := net.Listen("tcp", before); err == nil {
				_ = listener.Close()
				listener, token, carryOn = taken, was, true
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	_ = os.Unsetenv("TRICKCAST_CARRY_ON")
	if err != nil {
		tellUser("TrickCast could not start: " + err.Error())
		return
	}
	host := listener.Addr().String()
	a := newApp(folder)
	quit := make(chan struct{}, 1)
	name, _ := os.Hostname()
	hub := remote.New(folder, "TrickCast on "+strings.TrimSuffix(name, ".local"), nil)
	defer hub.Close()

	mux := http.NewServeMux()
	remotes := http.StripPrefix("/remote", hub.Handler())
	mux.HandleFunc("/remote/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/remote/state" { // the window is open while it shows the remote too
			_, leave := a.watch()
			defer leave()
		}
		remotes.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
		_, _ = w.Write(window)
	})
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		changed, leave := a.watch()
		defer leave()
		flush := http.NewResponseController(w)
		for {
			text, _ := json.Marshal(a.snapshot())
			if _, err := fmt.Fprintf(w, "data: %s\n\n", text); err != nil || flush.Flush() != nil {
				return
			}
			select {
			case <-changed:
			case <-time.After(2 * time.Second): // also how a closed window is noticed
			case <-r.Context().Done():
				return
			}
		}
	})
	mux.HandleFunc("POST /do", func(w http.ResponseWriter, r *http.Request) {
		var c command
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&c); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		a.do(c)
	})
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		given := r.URL.Query().Get("t")
		// The token keeps other programs and web pages out; the host check stops DNS tricks.
		if r.Host != host || r.URL.Path != "/" && r.URL.Path != "/remote/" && subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
			http.Error(w, "not allowed", http.StatusForbidden)
			return
		}
		if a.ended() && strings.HasPrefix(r.URL.Path, "/remote/") {
			if r.URL.Path == "/remote/" {
				http.Redirect(w, r, "/", http.StatusSeeOther)
			} else {
				http.Error(w, "TrickCast has been discontinued", http.StatusGone)
			}
			return
		}
		mux.ServeHTTP(w, r)
	})}
	go func() { _ = server.Serve(listener) }()
	go a.discover()
	go a.keepChecking()
	go a.keepAsking(hub.Close)

	address := "http://" + host + "/#" + token
	if carryOn {
		for range 40 { // the open window finds its way back within seconds
			if a.everWatched() {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	if os.Getenv("TRICKCAST_NO_WINDOW") != "" {
		fmt.Println(address)
	} else if carryOn && a.everWatched() {
		log.Print("updated, in the same window")
	} else if err := openWindow(address, filepath.Join(folder, "window")); err != nil {
		tellUser("TrickCast could not open its window: " + err.Error())
		return
	}
	go func() {
		opened := time.Now()
		for range time.Tick(time.Second) {
			alone := a.aloneFor()
			if alone > closeAfter && (a.everWatched() || time.Since(opened) > 90*time.Second) {
				quit <- struct{}{}
				return
			}
		}
	}()
	select {
	case <-quit:
		a.stopAndWait()
	case <-a.restart:
		a.stopAndWait()
		hub.Close()
		_ = server.Close()
		if err := startAgain(host, token); err != nil {
			tellUser("TrickCast is updated. Open it again.")
		}
	}
}

func dataFolder() string {
	base, err := os.UserConfigDir()
	if err != nil {
		base = os.TempDir()
	}
	folder := filepath.Join(base, "TrickCast")
	_ = os.MkdirAll(folder, 0o700)
	return folder
}
