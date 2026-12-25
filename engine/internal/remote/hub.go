// Package remote controls TVs over the network, in place of their own remotes:
// Google TV and Android TV, Samsung, LG and Roku, and older TVs by infrared.
// It keeps the TVs it has paired with, and serves the page that shows the buttons.
package remote

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// TV is one TV, found on the network or remembered.
type TV struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"` // android, samsung, lg, roku or infrared
	Name   string `json:"name"`
	Host   string `json:"host"`
	Model  string `json:"model"`
	MAC    string `json:"mac"`
	Secret string `json:"secret"` // what the TV gave us at pairing
}

type App struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Volume struct {
	Level int  `json:"level"`
	Max   int  `json:"max"`
	Muted bool `json:"muted"`
}

// Abilities is what the page may offer for the connected TV.
type Abilities struct {
	Text     bool `json:"text"`
	Replaces bool `json:"replaces"` // new text takes the place of the old
	Voice    bool `json:"voice"`
	Channels bool `json:"channels"`
	Pointer  bool `json:"pointer"` // the touchpad moves a pointer; elsewhere it swipes
	Hold     bool `json:"hold"`
	OnlyKeys bool `json:"onlyKeys"`
}

// shownTV is a TV as the page sees it, without its secret.
type shownTV struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Model  string `json:"model"`
	Paired bool   `json:"paired"`
	Near   bool   `json:"near"`
}

type State struct {
	TVs       []shownTV `json:"tvs"`
	Searching bool      `json:"searching"`
	Current   string    `json:"current"`
	Phase     string    `json:"phase"` // "", connecting, allow, code, ready or lost
	Message   string    `json:"message"`
	Error     string    `json:"error"`
	Can       Abilities `json:"can"`
	Volume    *Volume   `json:"volume"`
	Apps      []App     `json:"apps"`
	Asleep    bool      `json:"asleep"`
	Typing    int       `json:"typing"` // counts up when a text field opens on the TV
	Brands    []string  `json:"brands"` // for infrared; empty without the light
	Share     *Share    `json:"share"`
	CanShare  bool      `json:"canShare"`
}

var (
	errNoSuchKey    = errors.New("This TV has no such button.")
	errNotConnected = errors.New("The TV is not connected.")
	errWrongCode    = errors.New("That code did not match. Check the TV and try again.")
	errNotAllowed   = errors.New("The TV did not allow this. Try again, and choose Allow or Accept on the TV when it asks.")
	errForgotten    = errors.New("The TV has forgotten this device.")
	errCancelled    = errors.New("cancelled")
)

// driver speaks one kind of TV's language.
type driver interface {
	// run connects and stays until the connection fails or ctx ends.
	run(ctx context.Context) error
	key(name, how string) error // how is "" or "hold"
	text(string) error
	open(app string) error
	touch(what string, dx, dy int) error
	off() error // the power button, while connected
}

type voiced interface {
	voiceStart(context.Context) error
	voiceSound([]byte) error
	voiceEnd() error
}

type saved struct {
	TVs     []TV              `json:"tvs"`
	Current string            `json:"current"`
	Secrets map[string]string `json:"secrets"`
}

type Hub struct {
	file       string
	deviceName string
	blaster    Blaster
	certOnce   sync.Mutex
	ctx        context.Context
	close      context.CancelFunc

	mu       sync.Mutex
	keep     saved
	near     map[string]time.Time
	now      State
	link     *link
	watchers map[chan struct{}]bool
	sharing  *sharing
	look     chan struct{}
}

// New opens the remembered TVs in folder and connects to the last one used.
// deviceName is what TVs show when they ask to allow this device.
func New(folder, deviceName string, blaster Blaster) *Hub {
	if strings.TrimSpace(deviceName) == "" {
		deviceName = "TrickCast"
	}
	h := &Hub{file: filepath.Join(folder, "remotes.json"), deviceName: deviceName, blaster: blaster,
		near: map[string]time.Time{}, watchers: map[chan struct{}]bool{}, look: make(chan struct{}, 1)}
	h.ctx, h.close = context.WithCancel(context.Background())
	if text, err := os.ReadFile(h.file); err == nil {
		if err := json.Unmarshal(text, &h.keep); err != nil {
			log.Printf("remote: %s is damaged, starting afresh: %v", h.file, err)
			h.keep = saved{}
		}
	}
	if h.keep.Secrets == nil {
		h.keep.Secrets = map[string]string{}
	}
	if blaster != nil {
		h.now.Brands = irBrandNames()
	}
	go h.search()
	if h.keep.Current != "" {
		h.choose(h.keep.Current)
	}
	return h
}

func (h *Hub) Close() {
	h.share(false)
	h.close()
}

// save is called with the lock held.
func (h *Hub) save() {
	text, err := json.MarshalIndent(h.keep, "", " ")
	if err == nil {
		next := h.file + ".new"
		if err = os.WriteFile(next, text, 0o600); err == nil {
			err = os.Rename(next, h.file)
		}
	}
	if err != nil {
		log.Printf("remote: could not save: %v", err)
	}
}

func (h *Hub) secret(name string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.keep.Secrets[name]
}

func (h *Hub) keepSecret(name, value string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.keep.Secrets[name] = value
	h.save()
}

func (h *Hub) index(id string) int {
	return slices.IndexFunc(h.keep.TVs, func(t TV) bool { return t.ID == id })
}

func (h *Hub) snapshot() State {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.now
	s.TVs = []shownTV{}
	for _, t := range h.keep.TVs {
		_, near := h.near[t.ID]
		paired := t.Secret != "" || t.Kind == "infrared"
		if near || paired || t.ID == h.keep.Current {
			s.TVs = append(s.TVs, shownTV{t.ID, t.Kind, t.Name, t.Model, paired, near || t.Kind == "infrared"})
		}
	}
	slices.SortStableFunc(s.TVs, func(x, y shownTV) int {
		if x.Paired != y.Paired {
			if x.Paired {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
	})
	s.Current = h.keep.Current
	if s.Apps == nil {
		s.Apps = []App{}
	}
	if s.Brands == nil {
		s.Brands = []string{}
	}
	s.CanShare = true
	if h.sharing != nil {
		shown := h.sharing.shown()
		s.Share = &shown
	}
	return s
}

func (h *Hub) change(edit func(*State)) {
	h.mu.Lock()
	edit(&h.now)
	h.notify()
	h.mu.Unlock()
}

func (h *Hub) notify() {
	for w := range h.watchers {
		select {
		case w <- struct{}{}:
		default:
		}
	}
}

func (h *Hub) watch() (<-chan struct{}, func()) {
	w := make(chan struct{}, 1)
	h.mu.Lock()
	h.watchers[w] = true
	h.mu.Unlock()
	return w, func() { h.mu.Lock(); delete(h.watchers, w); h.mu.Unlock() }
}

// found notes a TV on the network, and that a known one may have a new address.
func (h *Hub) found(t TV) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.near[t.ID] = time.Now()
	if at := h.index(t.ID); at >= 0 {
		old := &h.keep.TVs[at]
		moved := old.Host != t.Host
		old.Host = t.Host
		if t.Name != "" && t.Name != t.Host {
			old.Name = t.Name
		}
		if t.MAC != "" {
			old.MAC = t.MAC
		}
		if moved {
			h.save()
			if h.link != nil && h.link.id == t.ID {
				h.link.hurry()
			}
		}
	} else {
		h.keep.TVs = append(h.keep.TVs, t)
	}
	h.notify()
}

// choose connects to a TV, leaving any other. An empty id only leaves.
func (h *Hub) choose(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.link != nil {
		h.link.stop()
		h.link = nil
	}
	h.now = State{Searching: h.now.Searching, Brands: h.now.Brands}
	h.keep.Current = ""
	if at := h.index(id); at >= 0 {
		h.keep.Current = id
		l := &link{hub: h, id: id, codes: make(chan string, 1), sooner: make(chan struct{}, 1)}
		var ctx context.Context
		ctx, l.stop = context.WithCancel(h.ctx)
		h.link = l
		h.now.Phase = "connecting"
		go l.keepConnected(ctx, h.keep.TVs[at].Kind)
	}
	h.save()
	h.notify()
}

func (h *Hub) forget(id string) {
	h.mu.Lock()
	current := h.keep.Current == id
	h.mu.Unlock()
	if current {
		h.choose("")
	}
	h.mu.Lock()
	if at := h.index(id); at >= 0 {
		h.keep.TVs[at].Secret = ""
		if _, near := h.near[id]; !near {
			h.keep.TVs = slices.Delete(h.keep.TVs, at, at+1)
		}
	}
	h.save()
	h.notify()
	h.mu.Unlock()
}

// link is the connection to the chosen TV, through failures and retries.
type link struct {
	hub    *Hub
	id     string
	stop   context.CancelFunc
	codes  chan string
	sooner chan struct{}

	mu     sync.Mutex
	driver driver
	isOpen bool
}

func (l *link) get() TV {
	l.hub.mu.Lock()
	defer l.hub.mu.Unlock()
	if at := l.hub.index(l.id); at >= 0 {
		return l.hub.keep.TVs[at]
	}
	return TV{ID: l.id}
}

func (l *link) remember(edit func(*TV)) {
	l.hub.mu.Lock()
	defer l.hub.mu.Unlock()
	if at := l.hub.index(l.id); at >= 0 && l.hub.link == l {
		before := l.hub.keep.TVs[at]
		edit(&l.hub.keep.TVs[at])
		if l.hub.keep.TVs[at] != before {
			l.hub.save()
			l.hub.notify()
		}
	}
}

// change edits what the page shows, unless another TV has been chosen since.
func (l *link) change(edit func(*State)) {
	l.hub.mu.Lock()
	defer l.hub.mu.Unlock()
	if l.hub.link == l {
		edit(&l.hub.now)
		l.hub.notify()
	}
}

func (l *link) waiting(message string) {
	l.change(func(s *State) { s.Phase, s.Message = "allow", message })
}

func (l *link) askCode(ctx context.Context, message string) (string, error) {
	select {
	case <-l.codes: // an old answer
	default:
	}
	l.change(func(s *State) { s.Phase, s.Message = "code", message })
	select {
	case code := <-l.codes:
		if code == "" {
			return "", errCancelled
		}
		l.change(func(s *State) { s.Phase, s.Message, s.Error = "connecting", "", "" })
		return code, nil
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(4 * time.Minute):
		return "", errCancelled
	}
}

func (l *link) ready(can Abilities, apps []App) {
	l.mu.Lock()
	l.isOpen = true
	l.mu.Unlock()
	l.change(func(s *State) {
		s.Phase, s.Message, s.Error, s.Can, s.Asleep = "ready", "", "", can, false
		if len(s.Apps) == 0 {
			s.Apps = apps
		}
	})
}

func (l *link) hurry() {
	select {
	case l.sooner <- struct{}{}:
	default:
	}
}

func (l *link) connected() driver {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.isOpen {
		return nil
	}
	return l.driver
}

func (l *link) keepConnected(ctx context.Context, kind string) {
	failures := 0
	for ctx.Err() == nil {
		var d driver
		var err error
		switch kind {
		case "android":
			d = &androidTV{link: l}
		case "samsung":
			d = &samsungTV{link: l}
		case "lg":
			d = &lgTV{link: l}
		case "roku":
			d = &rokuTV{link: l}
		case "infrared":
			d, err = newInfrared(l)
		default:
			err = errors.New("TrickCast does not know this kind of TV.")
		}
		if err == nil {
			l.mu.Lock()
			l.driver = d
			l.mu.Unlock()
			err = d.run(ctx)
		}
		l.mu.Lock()
		was := l.isOpen
		l.isOpen, l.driver = false, nil
		l.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		log.Printf("remote: %s: %v", kind, err)
		wait := 4 * time.Second
		switch {
		case errors.Is(err, errCancelled):
			go l.hub.choose("")
			return
		case errors.Is(err, errForgotten):
			l.remember(func(t *TV) { t.Secret = "" })
			if failures++; failures < 3 {
				l.change(func(s *State) { s.Phase = "connecting" })
				continue
			}
			l.change(func(s *State) { s.Phase, s.Message, s.Error = "lost", "", err.Error() })
			wait = 20 * time.Second
		case errors.Is(err, errWrongCode):
			l.change(func(s *State) { s.Phase, s.Error = "connecting", err.Error() })
			continue
		case errors.Is(err, errNotAllowed), kind == "infrared":
			l.change(func(s *State) { s.Phase, s.Message, s.Error = "lost", "", err.Error() })
			wait = 24 * time.Hour // not again until asked
		case was:
			failures = 0
			l.change(func(s *State) { s.Phase, s.Message, s.Volume = "connecting", "", nil })
			wait = time.Second
		default:
			l.change(func(s *State) {
				s.Phase, s.Message = "lost", "The TV is not answering. It may be off, or on a different network from this device."
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-l.sooner:
		case <-time.After(wait):
		}
	}
}

// Command is what the page asks for.
type Command struct {
	Do   string `json:"do"`
	ID   string `json:"id"`
	Text string `json:"text"`
	Name string `json:"name"`
	How  string `json:"how"`
	DX   int    `json:"dx"`
	DY   int    `json:"dy"`
	On   bool   `json:"on"`
}

func (h *Hub) current() *link {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.link
}

// Do carries out one command. What goes wrong is for the user to read.
func (h *Hub) Do(c Command) error {
	l := h.current()
	switch c.Do {
	case "select":
		h.choose(c.ID)
		return nil
	case "leave":
		h.choose("")
		return nil
	case "forget":
		h.forget(c.ID)
		return nil
	case "search":
		h.mu.Lock()
		clear(h.near)
		h.mu.Unlock()
		h.lookAgain()
		return nil
	case "add":
		return h.add(strings.TrimSpace(c.Text))
	case "infrared":
		if h.blaster == nil || !slices.Contains(irBrandNames(), c.Text) {
			return errors.New("There are no infrared codes for that.")
		}
		t := TV{ID: "infrared/" + c.Text, Kind: "infrared", Name: c.Text + " TV", Model: c.Text}
		h.mu.Lock()
		if h.index(t.ID) < 0 {
			h.keep.TVs = append(h.keep.TVs, t)
		}
		h.mu.Unlock()
		h.choose(t.ID)
		return nil
	case "share":
		return h.share(c.On)
	case "dismiss":
		h.change(func(s *State) { s.Error = "" })
		return nil
	}
	if l == nil {
		return errNotConnected
	}
	switch c.Do {
	case "code":
		select {
		case l.codes <- c.Text:
		default:
		}
		return nil
	case "retry":
		l.change(func(s *State) { s.Phase, s.Error, s.Message = "connecting", "", "" })
		l.hurry()
		return nil
	case "wake":
		return l.wake()
	}
	d := l.connected()
	if c.Do == "key" && c.Name == "power" {
		h.mu.Lock()
		asleep := h.now.Asleep
		h.mu.Unlock()
		if d == nil || asleep && l.get().Kind == "lg" { // an LG's button only turns it off
			return l.wake()
		}
		return d.off()
	}
	if d == nil {
		return errNotConnected
	}
	switch c.Do {
	case "key":
		return d.key(c.Name, c.How)
	case "text":
		if c.Text == "" || len(c.Text) > 2000 {
			return nil
		}
		return d.text(c.Text)
	case "open":
		return d.open(c.ID)
	case "touch":
		return d.touch(c.Name, c.DX, c.DY)
	}
	return errors.New("unknown command")
}

func (l *link) wake() error {
	mac := l.get().MAC
	if mac == "" {
		return errors.New("Turn the TV on by hand this once. TrickCast has to connect to it before it can turn it on.")
	}
	wakeUp(mac, l.get().Host)
	l.change(func(s *State) {
		if s.Phase == "lost" {
			s.Phase = "connecting"
		}
		s.Error, s.Message = "", "Turning the TV on. This can take half a minute."
	})
	go func() { // some TVs miss the first ones
		for range 4 {
			time.Sleep(1500 * time.Millisecond)
			wakeUp(mac, l.get().Host)
			l.hurry()
		}
	}()
	return nil
}
