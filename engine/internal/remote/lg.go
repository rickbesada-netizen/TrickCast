package remote

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// LG TVs with webOS. Protocol as documented by github.com/home-assistant-libs/aiowebostv,
// which is also where the registration message comes from; LG's own SDK published it.

var ( // changed by tests
	lgPort       = "3000"
	lgSecurePort = "3001"
)

//go:embed lg_register.json
var lgRegister []byte

var lgKeys = map[string]string{
	"home": "HOME", "back": "BACK", "up": "UP", "down": "DOWN", "left": "LEFT", "right": "RIGHT", "ok": "ENTER", "volup": "VOLUMEUP",
	"voldown": "VOLUMEDOWN", "mute": "MUTE", "menu": "MENU", "source": "INPUT_HUB", "rewind": "REWIND", "forward": "FASTFORWARD",
	"chup": "CHANNELUP", "chdown": "CHANNELDOWN", "info": "INFO", "guide": "GUIDE",
	"0": "0", "1": "1", "2": "2", "3": "3", "4": "4", "5": "5", "6": "6", "7": "7", "8": "8", "9": "9",
}

type lgMessage struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	URI     string          `json:"uri,omitempty"`
	Payload json.RawMessage `json:"payload"`
	Error   string          `json:"error,omitempty"`
}

var nothing = json.RawMessage("{}")

func dialLG(ctx context.Context, host string) (*socket, error) {
	ws, err := dialSocket(ctx, "wss://"+hostPort(host, lgSecurePort)+"/")
	if err != nil { // older models have only the plain one
		ws, err = dialSocket(ctx, "ws://"+hostPort(host, lgPort)+"/")
	}
	return ws, err
}

// greetLG asks who is there; anything but an LG TV answers wrongly or not at all.
func greetLG(ws *socket) (id string, err error) {
	if err := ws.sendJSON(lgMessage{Type: "hello", ID: "hello", Payload: nothing}); err != nil {
		return "", err
	}
	text, err := ws.read(5 * time.Second)
	if err != nil {
		return "", err
	}
	var hello lgMessage
	var about struct{ DeviceOS, DeviceUUID string }
	if json.Unmarshal(text, &hello) != nil || hello.Type != "hello" || json.Unmarshal(hello.Payload, &about) != nil {
		return "", errors.New("not an LG TV")
	}
	return about.DeviceUUID, nil
}

type lgTV struct {
	link *link

	mu      sync.Mutex
	ws      *socket
	pointer *socket
	count   int
	playing bool
}

func (l *lgTV) run(ctx context.Context) error {
	ws, err := dialLG(ctx, l.link.get().Host)
	if err != nil {
		return err
	}
	defer ws.close()
	defer context.AfterFunc(ctx, ws.close)()
	if _, err := greetLG(ws); err != nil {
		return err
	}
	// Newer models tell their model name only before registration.
	_ = ws.sendJSON(lgMessage{Type: "request", ID: "about", URI: "ssap://system/getSystemInfo", Payload: nothing})
	if err := l.register(ws); err != nil {
		return err
	}
	l.mu.Lock()
	l.ws = ws
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		if l.pointer != nil {
			l.pointer.close()
		}
		l.ws, l.pointer = nil, nil
		l.mu.Unlock()
	}()
	ask := func(id, uri string) {
		kind := "request"
		if id == "volume" || id == "power" || id == "apps" {
			kind = "subscribe"
		}
		_ = ws.sendJSON(lgMessage{Type: kind, ID: id, URI: "ssap://" + uri, Payload: nothing})
	}
	ask("pointer", "com.webos.service.networkinput/getPointerInputSocket")
	ask("network", "com.webos.service.connectionmanager/getinfo")
	ask("volume", "audio/getVolume")
	ask("power", "com.webos.service.tvpower/power/getPowerState")
	ask("apps", "com.webos.applicationManager/listLaunchPoints")
	go keepAlive(ctx, ws)
	for {
		text, err := ws.read(40 * time.Second)
		if err != nil {
			return err
		}
		var m lgMessage
		if json.Unmarshal(text, &m) != nil {
			continue
		}
		if m.Type == "error" {
			if m.ID == "pointer" {
				return errors.New("The TV would not take button presses: " + m.Error)
			}
			continue
		}
		if err := l.hear(ctx, m); err != nil {
			return err
		}
	}
}

func (l *lgTV) register(ws *socket) error {
	key := l.link.get().Secret
	send := func(signed bool) error {
		var payload map[string]any
		_ = json.Unmarshal(lgRegister, &payload)
		if key != "" {
			payload["client-key"] = key
		}
		if !signed {
			manifest := payload["manifest"].(map[string]any)
			delete(manifest, "signatures")
			delete(manifest, "signed")
		}
		return ws.sendJSON(map[string]any{"type": "register", "id": "register_0", "payload": payload})
	}
	if err := send(true); err != nil {
		return err
	}
	signed, patience := true, 15*time.Second
	for {
		text, err := ws.read(patience)
		if err != nil {
			if patience > 30*time.Second {
				return errNotAllowed
			}
			return err
		}
		var m lgMessage
		if json.Unmarshal(text, &m) != nil {
			continue
		}
		if m.ID == "about" {
			l.about(m)
			continue
		}
		switch m.Type {
		case "registered":
			var got struct {
				Key string `json:"client-key"`
			}
			_ = json.Unmarshal(m.Payload, &got)
			if got.Key != "" {
				l.link.remember(func(t *TV) { t.Secret = got.Key })
			}
			return nil
		case "response": // it is asking the person in front of it
			patience = time.Minute
			l.link.waiting("Choose Accept on the TV.")
		case "error":
			switch {
			case patience > 30*time.Second:
				return errNotAllowed
			case signed: // newer models refuse the signed message
				signed = false
				if err := send(false); err != nil {
					return err
				}
			default:
				return errors.New("The TV refused: " + m.Error)
			}
		}
	}
}

func (l *lgTV) about(m lgMessage) {
	var info struct{ ModelName string }
	if json.Unmarshal(m.Payload, &info) == nil && info.ModelName != "" {
		l.link.remember(func(t *TV) { t.Model = info.ModelName })
	}
}

func (l *lgTV) hear(ctx context.Context, m lgMessage) error {
	switch m.ID {
	case "about":
		l.about(m)
	case "pointer":
		var where struct{ SocketPath string }
		_ = json.Unmarshal(m.Payload, &where)
		pointer, err := dialSocket(ctx, where.SocketPath)
		if err != nil {
			return err
		}
		l.mu.Lock()
		if l.pointer != nil {
			l.pointer.close()
		}
		l.pointer = pointer
		l.mu.Unlock()
		go func() { // answers its pings, and drops everything if it breaks
			for {
				if _, err := pointer.read(24 * time.Hour); err != nil {
					l.mu.Lock()
					if l.pointer == pointer && l.ws != nil {
						l.ws.close()
					}
					l.mu.Unlock()
					return
				}
			}
		}()
		l.link.ready(Abilities{Text: true, Channels: true, Pointer: true}, nil)
	case "network":
		var info struct {
			WiredInfo, WifiInfo struct{ MacAddress string }
		}
		if json.Unmarshal(m.Payload, &info) == nil {
			// Both, since either may be the one in use.
			var macs []string
			for _, mac := range []string{info.WiredInfo.MacAddress, info.WifiInfo.MacAddress} {
				if mac != "" {
					macs = append(macs, mac)
				}
			}
			if len(macs) > 0 {
				l.link.remember(func(t *TV) { t.MAC = strings.Join(macs, ",") })
			}
		}
	case "volume":
		var v struct {
			Volume       *int
			Muted        bool
			VolumeStatus struct {
				Volume     *int
				MaxVolume  int
				MuteStatus bool
			}
		}
		if json.Unmarshal(m.Payload, &v) == nil {
			now := Volume{Max: 100, Muted: v.Muted || v.VolumeStatus.MuteStatus}
			level := v.Volume
			if v.VolumeStatus.Volume != nil {
				level = v.VolumeStatus.Volume
				if v.VolumeStatus.MaxVolume > 0 {
					now.Max = v.VolumeStatus.MaxVolume
				}
			}
			if level != nil && *level >= 0 {
				now.Level = *level
				l.link.change(func(s *State) { s.Volume = &now })
			}
		}
	case "power":
		var p struct{ State string }
		if json.Unmarshal(m.Payload, &p) == nil && p.State != "" {
			asleep := p.State == "Suspend" || p.State == "Active Standby" || p.State == "Power Off"
			l.link.change(func(s *State) { s.Asleep = asleep })
		}
	case "apps":
		var list struct {
			LaunchPoints []struct{ ID, Title string }
		}
		if json.Unmarshal(m.Payload, &list) == nil && len(list.LaunchPoints) > 0 {
			var apps []App
			for _, a := range list.LaunchPoints {
				if a.ID != "" && a.Title != "" {
					apps = append(apps, App{a.ID, a.Title})
				}
			}
			l.link.change(func(s *State) { s.Apps = favouritesFirst(apps) })
		}
	}
	return nil
}

func (l *lgTV) request(uri string, payload any) error {
	l.mu.Lock()
	ws := l.ws
	l.count++
	id := fmt.Sprintf("do_%d", l.count)
	l.mu.Unlock()
	if ws == nil {
		return errNotConnected
	}
	text, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return ws.sendJSON(lgMessage{Type: "request", ID: id, URI: "ssap://" + uri, Payload: text})
}

func (l *lgTV) point(text string) error {
	l.mu.Lock()
	pointer := l.pointer
	l.mu.Unlock()
	if pointer == nil {
		return errNotConnected
	}
	return pointer.send(text + "\n\n")
}

func (l *lgTV) key(name, _ string) error {
	switch name {
	case "play": // it has no key that does both
		l.mu.Lock()
		l.playing = !l.playing
		button := "PAUSE"
		if !l.playing {
			button = "PLAY"
		}
		l.mu.Unlock()
		return l.point("type:button\nname:" + button)
	case "enter":
		return l.request("com.webos.service.ime/sendEnterKey", struct{}{})
	case "backspace":
		return l.request("com.webos.service.ime/deleteCharacters", map[string]int{"count": 1})
	case "power":
		return l.off()
	}
	key, ok := lgKeys[name]
	if !ok {
		return errNoSuchKey
	}
	return l.point("type:button\nname:" + key)
}

func (l *lgTV) text(text string) error {
	return l.request("com.webos.service.ime/insertText", map[string]any{"text": text, "replace": 0})
}

func (l *lgTV) open(app string) error {
	return l.request("system.launcher/launch", map[string]string{"id": app})
}

func (l *lgTV) touch(what string, dx, dy int) error {
	switch what {
	case "move", "scroll":
		return l.point(fmt.Sprintf("type:%s\ndx:%d\ndy:%d\ndown:0", what, dx, dy))
	case "click":
		return l.point("type:click")
	}
	return errNoSuchKey
}

func (l *lgTV) off() error { return l.request("system/turnOff", struct{}{}) }
