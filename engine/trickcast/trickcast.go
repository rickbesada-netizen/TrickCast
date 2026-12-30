// Package trickcast is what the Android app calls (through gomobile): it starts
// a session with a TV, takes the frames the phone encoded, and reports back.
package trickcast

import (
	"context"
	"errors"
	"log"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"doubletake/internal/airplay"
	"doubletake/internal/browser"
	"doubletake/internal/gcast"
)

// Listener hears from a session, on any thread.
type Listener interface {
	// OnStatus: "connecting", "live" or "ended" (message is the reason, or "").
	OnStatus(status, message string)
	// OnCodeNeeded: the TV shows a PIN ("pin") or has a password ("password").
	OnCodeNeeded(kind string)
	// OnVideoWanted: start encoding the screen like this.
	OnVideoWanted(codec string, width, height, fps, kbps int)
	// OnAudioWanted: "pcm" (44.1 kHz stereo s16le) or "opus" (48 kHz stereo).
	OnAudioWanted(format string)
	OnKeyframeWanted()
	OnBitrateWanted(kbps int)
	// OnPlayback: PLAYING, PAUSED, BUFFERING or IDLE, and seconds.
	OnPlayback(state string, position, duration float64)
	// OnViewers: browsers watching.
	OnViewers(count int)
}

// Session is one running cast. Its methods may be called from any thread.
type Session struct {
	listener Listener
	ctx      context.Context
	cancel   context.CancelFunc
	endOnce  sync.Once

	mu      sync.Mutex
	config  []byte // the encoder's SPS and PPS
	video   func(data []byte, key bool, at time.Time) error
	audio   func(data []byte, samples int, at time.Time) error
	stopper func()
	stopped bool
	codes   chan string

	// BrowserCode and BrowserPort say where a browser session can be watched.
	BrowserCode string
	BrowserPort int
	player      *gcast.Player
	mirror      *gcast.Mirror
	airplay     *airplay.MirrorSession
}

func newSession(l Listener) *Session {
	s := &Session{listener: l, codes: make(chan string, 1)}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	return s
}

// SetDebug turns the engine's own log on.
func SetDebug(on bool) { airplay.SetDebugMode(on) }

// UseLittleMemory is for the part of the iPhone app that iOS closes at 50 MB.
func UseLittleMemory() {
	debug.SetGCPercent(30)
	debug.SetMemoryLimit(18 << 20)
}

func (s *Session) end(err error) {
	s.endOnce.Do(func() {
		s.mu.Lock()
		wasStopped := s.stopped
		s.stopped = true
		stopper := s.stopper
		s.mu.Unlock()
		s.cancel()
		if stopper != nil {
			stopper()
		}
		message := ""
		if err != nil && !wasStopped {
			message = plain(err)
			log.Printf("session ended: %v", err)
		}
		s.listener.OnStatus("ended", message)
	})
}

// attach installs what a started protocol offers, unless Stop came first.
func (s *Session) attach(stopper func(), set func()) bool {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		stopper()
		return false
	}
	s.stopper = stopper
	set()
	s.mu.Unlock()
	return true
}

// Stop ends the session. It returns at once; OnStatus("ended", "") follows.
func (s *Session) Stop() {
	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()
	s.cancel()
	go s.end(nil)
}

// SubmitCode answers OnCodeNeeded; an empty code gives up.
func (s *Session) SubmitCode(code string) {
	select {
	case s.codes <- strings.TrimSpace(code):
	default:
	}
}

// Kinds of WriteVideo data.
const (
	Delta  = 0
	Key    = 1
	Config = 2
)

// WriteVideo hands over one encoded frame, captured ageMicros ago.
func (s *Session) WriteVideo(data []byte, kind int, ageMicros int64) {
	at := time.Now().Add(-time.Duration(max(0, min(ageMicros, 500_000))) * time.Microsecond)
	s.mu.Lock()
	send := s.video
	if kind == Config {
		s.config = append([]byte(nil), data...)
		s.mu.Unlock()
		return
	}
	frame := make([]byte, 0, len(s.config)+len(data))
	if kind == Key {
		frame = append(frame, s.config...)
	}
	frame = append(frame, data...) // gomobile's buffer is only ours during the call
	s.mu.Unlock()
	if send != nil && len(data) > 0 {
		if err := send(frame, kind == Key, at); err != nil {
			go s.end(err)
		}
	}
}

// WriteAudio hands over PCM or one Opus packet; samples counts stereo pairs.
func (s *Session) WriteAudio(data []byte, samples int, ageMicros int64) {
	at := time.Now().Add(-time.Duration(max(0, min(ageMicros, 500_000))) * time.Microsecond)
	s.mu.Lock()
	send := s.audio
	s.mu.Unlock()
	if send != nil && len(data) > 0 {
		_ = send(append([]byte(nil), data...), samples, at)
	}
}

// SetVolume sets the TV's volume, 0 to 1, where the TV allows it.
func (s *Session) SetVolume(level float64) {
	s.mu.Lock()
	mirror, player, air := s.mirror, s.player, s.airplay
	s.mu.Unlock()
	level = max(0, min(1, level))
	go func() {
		switch {
		case mirror != nil:
			_ = mirror.SetVolume(level)
		case player != nil:
			_ = player.SetVolume(level)
		case air != nil:
			db := -144.0 // AirPlay's mute
			if level > 0 {
				db = -30 + 30*level
			}
			_ = air.SetReceiverVolume(db)
		}
	}()
}

// StartChromecast mirrors to a Google Cast device. codec is "vp8" or "h264".
func StartChromecast(host string, port int, codec string, width, height, fps, kbps int, sound bool, l Listener) *Session {
	s := newSession(l)
	go func() {
		l.OnStatus("connecting", "")
		mirror, err := gcast.StartMirror(s.ctx, gcast.MirrorConfig{
			Host: host, Port: port, Codec: codec, Width: width, Height: height, FPS: fps, Kbps: kbps,
			Delay: 400 * time.Millisecond, Audio: sound,
			OnBitrate: l.OnBitrateWanted, OnKeyframe: l.OnKeyframeWanted, OnEnded: s.end,
		})
		if err != nil {
			s.end(err)
			return
		}
		if !s.attach(mirror.Stop, func() {
			s.mirror, s.video, s.audio = mirror, mirror.SendVideo, mirror.SendAudio
		}) {
			return
		}
		l.OnVideoWanted(mirror.Format())
		if mirror.HasAudio() {
			l.OnAudioWanted("opus")
		}
		l.OnStatus("live", "")
	}()
	return s
}

// StartBrowser shows the screen on a web page the phone serves.
func StartBrowser(port, width, height, fps, kbps int, l Listener) (*Session, error) {
	s := newSession(l)
	server, err := browser.Start(port, width, height, l.OnKeyframeWanted, l.OnViewers)
	if err != nil {
		return nil, err
	}
	s.BrowserCode, s.BrowserPort = server.Code, server.Port
	s.attach(server.Stop, func() { s.video = server.SendVideo })
	go func() {
		l.OnVideoWanted("h264", width, height, fps, kbps)
		l.OnStatus("live", "")
	}()
	return s, nil
}

// PlayFile plays an open file (its descriptor becomes the engine's) on a Cast
// device; localIP is the phone's address as the TV sees it.
func PlayFile(fd int, size int64, localIP, host string, port int, contentType, title string, l Listener) *Session {
	s := newSession(l)
	file := os.NewFile(uintptr(fd), "media")
	server, err := serveFile(file, size, contentType)
	if err != nil {
		_ = file.Close()
		go s.end(err)
		return s
	}
	s.play(server.url(localIP), host, port, contentType, title, server.close)
	return s
}

// PlayPath is PlayFile for a computer, where files have names.
func PlayPath(path, localIP, host string, port int, contentType, title string, l Listener) (*Session, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	server, err := serveFile(file, 0, contentType)
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	s := newSession(l)
	s.play(server.url(localIP), host, port, contentType, title, server.close)
	return s, nil
}

// PlayLink plays a direct link to a video, song or picture on a Cast device.
func PlayLink(link, host string, port int, contentType, title string, l Listener) *Session {
	s := newSession(l)
	s.play(link, host, port, contentType, title, func() {})
	return s
}

func (s *Session) play(url, host string, port int, contentType, title string, cleanup func()) {
	go func() {
		s.listener.OnStatus("connecting", "")
		player, err := gcast.StartPlayer(s.ctx, host, port, url, contentType, title, func(p gcast.Playback) {
			s.listener.OnPlayback(p.State, p.Position, p.Duration)
		}, func(err error) {
			cleanup()
			s.end(err)
		})
		if err != nil {
			cleanup()
			s.end(err)
			return
		}
		if s.attach(player.Stop, func() { s.player = player }) {
			s.listener.OnStatus("live", "")
		}
	}()
}

func (s *Session) withPlayer(do func(*gcast.Player) error) {
	s.mu.Lock()
	player := s.player
	s.mu.Unlock()
	if player != nil {
		go func() { _ = do(player) }()
	}
}

func (s *Session) Play()  { s.withPlayer((*gcast.Player).Play) }
func (s *Session) Pause() { s.withPlayer((*gcast.Player).Pause) }
func (s *Session) Seek(seconds float64) {
	s.withPlayer(func(p *gcast.Player) error { return p.Seek(seconds) })
}

// plain says the usual failures the way a person would.
func plain(err error) string {
	text := err.Error()
	low := strings.ToLower(text)
	switch {
	case errors.Is(err, errGaveUp):
		return "Pairing was cancelled."
	case errors.Is(err, airplay.ErrReceiverNotAuthenticated):
		return "This TV did not prove it is the one you paired with. If you reset or replaced it, forget its pairing in Settings and connect again."
	case strings.Contains(text, "AAC-ELD encoder is unavailable"):
		return "This TV only takes a sound format this app cannot make. Turn off \"Send sound\" and connect again to mirror the picture."
	case strings.Contains(low, "connection refused"), strings.Contains(low, "no route"), strings.Contains(low, "unreachable"),
		strings.Contains(low, "i/o timeout"), strings.Contains(low, "deadline exceeded"):
		return "Could not reach the TV. Check that it is on and on the same Wi-Fi as this phone. (" + text + ")"
	}
	if text == "" {
		return "The cast ended."
	}
	return strings.ToUpper(text[:1]) + text[1:]
}
