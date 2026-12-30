package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"doubletake/internal/airplay"
	"doubletake/internal/desktop"
	"doubletake/internal/updater"
	"doubletake/trickcast"
)

type device struct {
	Kind  string `json:"kind"` // cast, airplay or browser
	Name  string `json:"name"`
	Host  string `json:"host"`
	Port  int    `json:"port"`
	ID    string `json:"id"`
	Model string `json:"model"`
}

func (d device) key() string { return d.Kind + "/" + cmp.Or(d.ID, d.Host+d.Name) }

type settings struct {
	FullHD     bool `json:"fullHd"`
	Sound      bool `json:"sound"`
	Smooth     bool `json:"smooth"`
	SharpCast  bool `json:"sharpCast"`
	OlderSound bool `json:"olderSound"`
}

type state struct {
	Phase       string   `json:"phase"` // idle, connecting or live
	Device      *device  `json:"device"`
	Media       string   `json:"media"`
	Note        string   `json:"note"`
	Error       string   `json:"error"`
	CodeNeeded  string   `json:"codeNeeded"`
	Address     string   `json:"address"`
	BrowserCode string   `json:"browserCode"`
	Viewers     int      `json:"viewers"`
	Picture     string   `json:"picture"`
	Sound       bool     `json:"sound"`
	Playback    string   `json:"playback"`
	Position    float64  `json:"position"`
	Duration    float64  `json:"duration"`
	Devices     []device `json:"devices"`
	Settings    settings `json:"settings"`
	Forgotten   bool     `json:"forgotten"`
	CanMirror   bool     `json:"canMirror"`
	Build       int      `json:"build"`
	Version     string   `json:"version"`
	Update      update   `json:"update"`
	Ended       bool     `json:"ended"`
	EndedNote   string   `json:"endedNote"`
	EndedLink   string   `json:"endedLink"`
}

type command struct {
	Do       string    `json:"do"`
	Device   device    `json:"device"`
	Text     string    `json:"text"`
	Number   float64   `json:"number"`
	Settings *settings `json:"settings"`
}

type app struct {
	folder string

	mu       sync.Mutex
	now      state
	devices  map[string]device
	watchers map[chan struct{}]bool
	watched  bool
	lastSeen time.Time
	cast     *cast
	update   update
	notice   updater.Notice

	updater  updater.Updater
	updating sync.Mutex // guards release
	release  *updater.Release
	restart  chan struct{}
}

func newApp(folder string) *app {
	a := &app{folder: folder, devices: map[string]device{}, watchers: map[chan struct{}]bool{}, lastSeen: time.Now(),
		updater: newUpdater(), restart: make(chan struct{}, 1)}
	a.now = state{Phase: "idle", Settings: settings{FullHD: true, Sound: true}}
	if text, err := os.ReadFile(a.settingsFile()); err == nil {
		_ = json.Unmarshal(text, &a.now.Settings)
	}
	a.notice = updater.KeptNotice(a.noticeFile())
	return a
}

func (a *app) noticeFile() string   { return filepath.Join(a.folder, "status.json") }
func (a *app) settingsFile() string { return filepath.Join(a.folder, "settings.json") }
func (a *app) pairings() string     { return filepath.Join(a.folder, "airplay-pairings.json") }

func (a *app) snapshot() state {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.now
	s.CanMirror = runtime.GOOS == "windows"
	s.Build, s.Update = a.updater.Build, a.update
	s.Version = "1.0." + itoa(s.Build)
	if a.notice.Ended() {
		s.Ended, s.EndedNote, s.EndedLink = true, a.notice.Message, a.notice.Link
	}
	s.Devices = make([]device, 0, len(a.devices))
	for _, d := range a.devices {
		s.Devices = append(s.Devices, d)
	}
	slices.SortFunc(s.Devices, func(x, y device) int {
		return cmp.Or(strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)), -strings.Compare(x.Kind, y.Kind), strings.Compare(x.ID, y.ID))
	})
	return s
}

func (a *app) change(edit func(*state)) {
	a.mu.Lock()
	edit(&a.now)
	a.notify()
	a.mu.Unlock()
}

func (a *app) notify() {
	for w := range a.watchers {
		select {
		case w <- struct{}{}:
		default:
		}
	}
}

func (a *app) watch() (<-chan struct{}, func()) {
	w := make(chan struct{}, 1)
	a.mu.Lock()
	a.watchers[w], a.watched = true, true
	a.mu.Unlock()
	return w, func() {
		a.mu.Lock()
		delete(a.watchers, w)
		a.lastSeen = time.Now()
		a.mu.Unlock()
	}
}

func (a *app) aloneFor() time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.watchers) > 0 {
		return 0
	}
	return time.Since(a.lastSeen)
}

func (a *app) everWatched() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.watched
}

func (a *app) found(d device) {
	if d.Host == "" || d.Port == 0 {
		return
	}
	a.mu.Lock()
	if a.devices[d.key()] != d {
		a.devices[d.key()] = d
		a.notify()
	}
	a.mu.Unlock()
}

// discover searches for as long as the app runs, starting afresh now and then so
// that a change of network is noticed.
func (a *app) discover() {
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		var both sync.WaitGroup
		both.Add(2)
		go func() {
			defer both.Done()
			quietly(airplay.BrowseAirPlayDevices(ctx, func(d airplay.AirPlayDevice) {
				if d.RAOPOnly || strings.HasPrefix(d.Model, "AudioAccessory") || d.Features != 0 && !d.SupportsScreen() {
					return
				}
				a.found(device{"airplay", d.Name, d.IP, d.Port, d.DeviceID, d.Model})
			}))
		}()
		go func() {
			defer both.Done()
			quietly(airplay.BrowseCastDevices(ctx, func(d airplay.CastDevice) {
				if d.Screen {
					a.found(device{"cast", d.Name, d.IP, d.Port, d.ID, d.Model})
				}
			}))
		}()
		both.Wait()
		cancel()
		time.Sleep(2 * time.Second)
	}
}

func quietly(err error) {
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		log.Printf("search: %v", err)
	}
}

func (a *app) current() *cast {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cast
}

func (a *app) do(c command) {
	running := a.current()
	if a.ended() && c.Do != "stop" && c.Do != "dismiss" {
		return
	}
	switch c.Do {
	case "mirror":
		a.begin(c.Device, "", func(l *cast) (*trickcast.Session, error) { return a.mirror(c.Device, l) })
	case "file":
		go func() {
			path, ok := pickFile()
			if !ok {
				return
			}
			a.begin(c.Device, filepath.Base(path), func(l *cast) (*trickcast.Session, error) {
				return trickcast.PlayPath(path, addressTowards(c.Device.Host), c.Device.Host, c.Device.Port, mediaType(path), filepath.Base(path), l)
			})
		}()
	case "link":
		a.begin(c.Device, c.Text, func(l *cast) (*trickcast.Session, error) {
			return trickcast.PlayLink(c.Text, c.Device.Host, c.Device.Port, mediaType(strings.SplitN(c.Text, "?", 2)[0]), c.Text, l), nil
		})
	case "dismiss":
		a.change(func(s *state) { s.Error = "" })
	case "check":
		go a.checkForUpdate(true)
	case "update":
		go a.installUpdate()
	case "search":
		a.mu.Lock()
		clear(a.devices)
		a.notify()
		a.mu.Unlock()
	case "settings":
		if c.Settings != nil {
			a.change(func(s *state) { s.Settings = *c.Settings })
			if text, err := json.Marshal(c.Settings); err == nil {
				_ = os.WriteFile(a.settingsFile(), text, 0o600)
			}
		}
	case "forget":
		if err := trickcast.ForgetPairings(a.pairings()); err == nil {
			a.change(func(s *state) { s.Forgotten = true })
		}
	}
	if running == nil {
		return
	}
	<-running.ready
	if running.session == nil {
		return
	}
	switch c.Do {
	case "stop":
		running.session.Stop()
	case "code":
		a.change(func(s *state) { s.CodeNeeded = "" })
		running.session.SubmitCode(c.Text)
	case "volume":
		running.session.SetVolume(c.Number)
	case "pause":
		running.session.Pause()
	case "resume":
		running.session.Play()
	case "seek":
		running.session.Seek(c.Number)
	}
}

func (a *app) begin(d device, media string, start func(*cast) (*trickcast.Session, error)) {
	if old := a.current(); old != nil {
		old.stop()
	}
	c := &cast{app: a, ready: make(chan struct{}), done: make(chan struct{})}
	a.mu.Lock()
	a.cast = c
	a.now = state{Phase: "connecting", Device: &d, Media: media, Settings: a.now.Settings}
	a.notify()
	a.mu.Unlock()
	session, err := start(c)
	c.session = session
	close(c.ready)
	if err != nil {
		c.OnStatus("ended", err.Error())
	}
}

func (a *app) mirror(d device, l *cast) (*trickcast.Session, error) {
	s := a.snapshot().Settings
	width, height, kbps, fps := 1280, 720, 4500, 30
	if s.FullHD {
		width, height, kbps = 1920, 1080, 8000
	}
	if s.Smooth {
		fps, kbps = 60, kbps*3/2
	}
	switch d.Kind {
	case "cast":
		codec := "vp8"
		if s.SharpCast {
			codec = "h264"
		}
		return trickcast.StartChromecast(d.Host, d.Port, codec, width, height, fps, kbps, s.Sound, l), nil
	case "airplay":
		name, _ := os.Hostname()
		return trickcast.StartAirPlay(d.Host, d.Port, d.ID, a.pairings(), name, width, height, fps, kbps, s.Sound, s.OlderSound, l), nil
	}
	address := addressTowards("192.0.2.1") // never contacted: only asks which way out is used
	if address == "" {
		return nil, errors.New("Connect this computer to a network first.")
	}
	session, err := trickcast.StartBrowser(8080, width, height, fps, kbps, l)
	if err == nil {
		a.change(func(now *state) {
			now.Address = "http://" + net.JoinHostPort(address, itoa(session.BrowserPort))
			now.BrowserCode = session.BrowserCode
		})
	}
	return session, err
}

func (a *app) stopAndWait() {
	if c := a.current(); c != nil {
		c.stop()
	}
}

// cast is one session and the capture feeding it.
type cast struct {
	app     *app
	session *trickcast.Session
	ready   chan struct{} // closed once session is set
	done    chan struct{}

	mu        sync.Mutex
	ended     bool
	video     *desktop.Video
	stopSound func()
}

// change edits what the window shows, unless this cast is over or replaced.
func (c *cast) change(edit func(*state)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ended && c.app.current() == c {
		c.app.change(edit)
	}
}

func (c *cast) stop() {
	<-c.ready
	if c.session == nil {
		return
	}
	c.session.Stop()
	select {
	case <-c.done:
	case <-time.After(4 * time.Second):
	}
}

func (c *cast) OnStatus(status, message string) {
	switch status {
	case "live":
		c.change(func(s *state) { s.Phase, s.Note, s.CodeNeeded = "live", message, "" })
	case "ended":
		c.mu.Lock()
		if c.ended {
			c.mu.Unlock()
			return
		}
		c.ended = true
		video, stopSound := c.video, c.stopSound
		if c.app.current() == c {
			c.app.change(func(s *state) {
				if message == "" {
					message = s.Error
				}
				*s = state{Phase: "idle", Error: message, Settings: s.Settings}
			})
		}
		c.mu.Unlock()
		go func() { // not on the capture's own thread, which this waits for
			if video != nil {
				video.Stop()
			}
			if stopSound != nil {
				stopSound()
			}
			close(c.done)
		}()
	}
}

func (c *cast) OnCodeNeeded(kind string) { c.change(func(s *state) { s.CodeNeeded = kind }) }

func (c *cast) OnVideoWanted(codec string, width, height, fps, kbps int) {
	<-c.ready
	fail := func(err error) {
		log.Printf("capture: %v", err)
		c.change(func(s *state) { s.Error = "This computer's screen could not be captured. (" + err.Error() + ")" })
		c.session.Stop()
	}
	video, err := desktop.StartVideo(codec, width, height, fps, kbps, func(data []byte, key bool, age time.Duration) {
		kind := trickcast.Delta
		if key {
			kind = trickcast.Key
		}
		c.session.WriteVideo(data, kind, age.Microseconds())
	}, fail)
	if err != nil {
		fail(err)
		return
	}
	c.mu.Lock()
	c.video = video
	late := c.ended
	c.mu.Unlock()
	if late {
		video.Stop()
		return
	}
	c.change(func(s *state) { s.Picture = itoa(height) + "p" })
}

func (c *cast) OnAudioWanted(format string) {
	<-c.ready
	stop, err := desktop.StartSound(format == "opus", func(data []byte, samples int, age time.Duration) {
		c.session.WriteAudio(data, samples, age.Microseconds())
	})
	if err != nil {
		log.Printf("sound: %v", err)
		c.change(func(s *state) { s.Note = "The computer's sound could not be recorded, so only the picture is sent." })
		return
	}
	c.mu.Lock()
	c.stopSound = stop
	late := c.ended
	c.mu.Unlock()
	if late {
		stop()
		return
	}
	c.change(func(s *state) { s.Sound = true })
}

func (c *cast) running() *desktop.Video {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended {
		return nil
	}
	return c.video
}

func (c *cast) OnKeyframeWanted() {
	if v := c.running(); v != nil {
		go v.RequestKeyframe()
	}
}

func (c *cast) OnBitrateWanted(kbps int) {
	if v := c.running(); v != nil {
		go v.SetBitrate(kbps)
	}
}

func (c *cast) OnPlayback(playback string, position, duration float64) {
	c.change(func(s *state) { s.Playback, s.Position, s.Duration = playback, position, duration })
}

func (c *cast) OnViewers(count int) { c.change(func(s *state) { s.Viewers = count }) }

// addressTowards is this computer's own address on the way to host. Sends nothing.
func addressTowards(host string) string {
	conn, err := net.Dial("udp", net.JoinHostPort(host, "9"))
	if err != nil {
		return ""
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String()
}
