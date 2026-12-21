// trickcast-try drives the app's engine from a computer with pre-encoded media
// (tools/make_media.py), against a real or simulated TV.
package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"doubletake/trickcast"
)

type unit struct {
	kind byte
	data []byte
}

func load(path string) []unit {
	raw, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	var units []unit
	for len(raw) >= 5 {
		n := int(binary.BigEndian.Uint32(raw[1:5]))
		units = append(units, unit{raw[0], raw[5 : 5+n]})
		raw = raw[5+n:]
	}
	return units
}

type tv struct {
	mu        sync.Mutex
	session   *trickcast.Session
	media     string
	code      string
	keyframes int
	done      chan struct{}
	stop      chan struct{}
	ready     chan struct{}
}

func (t *tv) OnStatus(status, message string) {
	fmt.Println("status:", status, message)
	if status == "ended" {
		close(t.done)
	}
}
func (t *tv) OnCodeNeeded(kind string) {
	fmt.Println("code needed:", kind)
	<-t.ready
	t.session.SubmitCode(t.code)
}
func (t *tv) OnKeyframeWanted()                 { t.mu.Lock(); t.keyframes++; t.mu.Unlock() }
func (t *tv) OnBitrateWanted(kbps int)          { fmt.Println("bitrate:", kbps) }
func (t *tv) OnPlayback(s string, p, d float64) { fmt.Printf("playback: %s %.1f/%.1f\n", s, p, d) }
func (t *tv) OnViewers(n int)                   { fmt.Println("viewers:", n) }

func (t *tv) OnVideoWanted(codec string, width, height, fps, kbps int) {
	fmt.Println("video:", codec, width, height, fps, kbps)
	go t.feed(load(t.media+"/"+codec+".bin"), time.Second/30, func(u unit) {
		t.session.WriteVideo(u.data, int(u.kind), 20_000)
	})
}

func (t *tv) OnAudioWanted(format string) {
	fmt.Println("audio:", format)
	if format == "opus" {
		go t.feed(load(t.media+"/opus.bin"), 20*time.Millisecond, func(u unit) { t.session.WriteAudio(u.data, 960, 20_000) })
		return
	}
	pcm := make([]byte, 441*4)
	for i := 0; i < 441; i++ {
		v := uint16(int16((i % 100) * 40))
		binary.LittleEndian.PutUint16(pcm[i*4:], v)
		binary.LittleEndian.PutUint16(pcm[i*4+2:], v)
	}
	go t.feed([]unit{{0, pcm}}, 10*time.Millisecond, func(u unit) { t.session.WriteAudio(u.data, 441, 10_000) })
}

func (t *tv) feed(units []unit, every time.Duration, write func(unit)) {
	<-t.ready
	next := time.Now()
	for i := 0; ; i++ {
		u := units[i%len(units)]
		write(u)
		if u.kind == trickcast.Config {
			continue
		}
		next = next.Add(every)
		select {
		case <-time.After(time.Until(next)):
		case <-t.stop:
			return
		}
	}
}

func main() {
	mode := flag.String("mode", "airplay", "airplay, cast, browser or file")
	host := flag.String("host", "127.0.0.1", "TV address")
	port := flag.Int("port", 7000, "TV port")
	media := flag.String("media", ".", "folder made by make_media.py")
	codec := flag.String("codec", "vp8", "vp8 or h264")
	code := flag.String("code", "", "PIN or password to answer with")
	saved := flag.String("saved", "/tmp/trickcast-pairings.json", "pairings file")
	file := flag.String("file", "", "file to play")
	older := flag.Bool("older-sound", false, "set AirPlay sound up the older way")
	seconds := flag.Int("seconds", 6, "how long")
	flag.Parse()
	t := &tv{media: *media, code: *code, done: make(chan struct{}), stop: make(chan struct{}), ready: make(chan struct{})}
	switch *mode {
	case "airplay":
		t.session = trickcast.StartAirPlay(*host, *port, "", *saved, "Test phone", 1280, 720, 30, 4000, true, *older, t)
	case "cast":
		t.session = trickcast.StartChromecast(*host, *port, *codec, 1280, 720, 30, 4000, true, t)
	case "browser":
		var err error
		if t.session, err = trickcast.StartBrowser(*port, 1280, 720, 30, 4000, t); err != nil {
			panic(err)
		}
		fmt.Println("browser:", t.session.BrowserPort, t.session.BrowserCode)
	case "file":
		f, err := os.Open(*file)
		if err != nil {
			panic(err)
		}
		size, _ := f.Seek(0, io.SeekEnd)
		t.session = trickcast.PlayFile(int(f.Fd()), size, "127.0.0.1", *host, *port, "video/mp4", "Test", t)
	}
	close(t.ready)
	select {
	case <-time.After(time.Duration(*seconds) * time.Second):
		close(t.stop)
		t.session.Stop()
		<-t.done
	case <-t.done:
	}
	time.Sleep(700 * time.Millisecond)
	fmt.Println("keyframes asked for:", t.keyframes)
}
