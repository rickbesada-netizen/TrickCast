package gcast

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

const mediaApp = "CC1AD845" // Google's default media receiver

// Playback is what the TV says it is doing.
type Playback struct {
	State    string // PLAYING, PAUSED, BUFFERING, IDLE
	Position float64
	Duration float64
}

// Player plays one URL on a Cast device's default media receiver.
type Player struct {
	channel  *channel
	app      *app
	onStatus func(Playback)
	onEnded  func(error)

	mu       sync.Mutex
	session  int
	duration float64
	started  bool

	ended   chan struct{}
	endOnce sync.Once
}

// StartPlayer loads url (video, audio or a picture, by contentType) on the TV.
func StartPlayer(ctx context.Context, host string, port int, url, contentType, title string, onStatus func(Playback), onEnded func(error)) (*Player, error) {
	p := &Player{onStatus: onStatus, onEnded: onEnded, ended: make(chan struct{})}
	c, err := dial(ctx, host, port, p.onMessage)
	if err != nil {
		return nil, fmt.Errorf("could not connect: %w", err)
	}
	p.channel = c
	launched, err := c.launch(ctx, mediaApp)
	if err != nil {
		c.close()
		return nil, err
	}
	p.mu.Lock()
	p.app = launched
	p.mu.Unlock()
	reply, err := c.request(ctx, nsMedia, launched.transport, "requestId", object{
		"type": "LOAD", "autoplay": true, "currentTime": 0,
		"media": object{
			"contentId": url, "contentUrl": url, "contentType": contentType, "streamType": "BUFFERED",
			"metadata": object{"metadataType": 0, "title": title},
		},
	}, 30*time.Second)
	if err == nil && reply["type"] != "MEDIA_STATUS" {
		err = errors.New("the TV could not play this file; its format may not be supported")
	}
	if err != nil {
		c.stopApp(launched)
		c.close()
		return nil, err
	}
	go p.poll()
	return p, nil
}

func (p *Player) onMessage(namespace, source string, payload object) {
	p.mu.Lock()
	running := p.app
	p.mu.Unlock()
	if running == nil {
		return
	}
	switch payload["type"] {
	case "RECEIVER_STATUS":
		if found := findApp(payload, mediaApp); found == nil || found.session != running.session {
			p.finish(nil, false)
		}
	case "CLOSE":
		if namespace == nsConnection && source == running.transport {
			p.finish(nil, false)
		}
	case "MEDIA_STATUS":
		p.onMediaStatus(payload)
	}
}

func (p *Player) onMediaStatus(payload object) {
	list, _ := payload["status"].([]any)
	if len(list) == 0 {
		return
	}
	status, _ := list[0].(map[string]any)
	media, _ := status["media"].(map[string]any)
	p.mu.Lock()
	if id := whole(status["mediaSessionId"]); id != 0 {
		p.session = id
	}
	if d, ok := media["duration"].(float64); ok {
		p.duration = d
	}
	now := Playback{Duration: p.duration}
	now.State, _ = status["playerState"].(string)
	now.Position, _ = status["currentTime"].(float64)
	p.started = p.started || now.State == "PLAYING" || now.State == "PAUSED"
	p.mu.Unlock()
	p.onStatus(now)
	if now.State == "IDLE" {
		switch status["idleReason"] {
		case "ERROR":
			p.finish(errors.New("the TV could not play this file; its format may not be supported"), true)
		case "FINISHED", "CANCELLED":
			p.finish(nil, true)
		}
	}
}

func (p *Player) poll() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			_ = p.channel.send(nsMedia, p.app.transport, object{"type": "GET_STATUS", "requestId": 0})
		case <-p.channel.closed:
			p.finish(errChannelClosed, false)
			return
		case <-p.ended:
			return
		}
	}
}

func (p *Player) command(payload object) error {
	p.mu.Lock()
	payload["mediaSessionId"], payload["requestId"] = p.session, 0
	p.mu.Unlock()
	return p.channel.send(nsMedia, p.app.transport, payload)
}

func (p *Player) Play() error  { return p.command(object{"type": "PLAY"}) }
func (p *Player) Pause() error { return p.command(object{"type": "PAUSE"}) }
func (p *Player) Seek(seconds float64) error {
	return p.command(object{"type": "SEEK", "currentTime": seconds})
}
func (p *Player) SetVolume(level float64) error { return p.channel.setVolume(level) }
func (p *Player) Stop()                         { p.finish(nil, true) }

func (p *Player) finish(err error, stopApp bool) {
	p.endOnce.Do(func() {
		close(p.ended)
		go func() {
			if stopApp {
				p.channel.stopApp(p.app)
			}
			p.channel.close()
			p.onEnded(err)
		}()
	})
}
