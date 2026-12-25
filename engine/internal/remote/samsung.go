package remote

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Samsung TVs from 2016 on (Tizen). Protocol as documented by
// github.com/xchwarze/samsung-tv-ws-api.

var ( // changed by tests
	samsungPort       = "8001"
	samsungSecurePort = "8002"
)

var samsungKeys = map[string]string{
	"home": "KEY_HOME", "back": "KEY_RETURN", "up": "KEY_UP", "down": "KEY_DOWN", "left": "KEY_LEFT", "right": "KEY_RIGHT", "ok": "KEY_ENTER",
	"volup": "KEY_VOLUP", "voldown": "KEY_VOLDOWN", "mute": "KEY_MUTE", "power": "KEY_POWER", "menu": "KEY_MENU", "source": "KEY_SOURCE",
	"play": "KEY_PLAY_BACK", "rewind": "KEY_REWIND", "forward": "KEY_FF", "chup": "KEY_CHUP", "chdown": "KEY_CHDOWN",
	"info": "KEY_INFO", "guide": "KEY_GUIDE", "0": "KEY_0", "1": "KEY_1", "2": "KEY_2", "3": "KEY_3", "4": "KEY_4", "5": "KEY_5",
	"6": "KEY_6", "7": "KEY_7", "8": "KEY_8", "9": "KEY_9",
}

// Shown until the TV lists its own apps, which newer ones refuse to do.
// Several numbers: Samsung used different ones over the years.
var samsungApps = []App{
	{"111299001912", "YouTube"}, {"3201907018807,11101200001", "Netflix"}, {"3201910019365,3201512006785", "Prime Video"},
	{"3201901017640", "Disney+"}, {"3201807016597", "Apple TV"}, {"3201606009684", "Spotify"}, {"3201512006963", "Plex"},
}

type samsungInfo struct {
	Device struct {
		Name      string `json:"name"`
		Model     string `json:"modelName"`
		MAC       string `json:"wifiMac"`
		TokenAuth string `json:"TokenAuthSupport"`
		Type      string `json:"type"`
		ID        string `json:"id"`
		Power     string `json:"PowerState"`
	} `json:"device"`
}

func askSamsung(ctx context.Context, host string) (samsungInfo, error) {
	var info samsungInfo
	err := getJSON(ctx, "http://"+hostPort(host, samsungPort)+"/api/v2/", &info)
	if err == nil && info.Device.Type != "" && !strings.Contains(info.Device.Type, "Samsung") {
		err = errors.New("not a Samsung TV")
	}
	return info, err
}

type samsungTV struct {
	link *link

	mu    sync.Mutex
	ws    *socket
	typed bool
}

func (s *samsungTV) run(ctx context.Context) error {
	info, err := askSamsung(ctx, s.link.get().Host)
	if err != nil {
		return err
	}
	s.link.remember(func(t *TV) {
		t.Name, t.Model = strings.TrimPrefix(info.Device.Name, "[TV] "), info.Device.Model
		if info.Device.MAC != "" {
			t.MAC = info.Device.MAC
		}
	})
	query := url.Values{"name": {base64.StdEncoding.EncodeToString([]byte(s.link.hub.deviceName))}}
	address := "ws://" + hostPort(s.link.get().Host, samsungPort)
	if info.Device.TokenAuth == "true" {
		address = "wss://" + hostPort(s.link.get().Host, samsungSecurePort)
		if s.link.get().Secret != "" {
			query.Set("token", s.link.get().Secret)
		}
	}
	if s.link.get().Secret == "" {
		s.link.waiting("Choose Allow on the TV.")
	}
	ws, err := dialSocket(ctx, address+"/api/v2/channels/samsung.remote.control?"+query.Encode())
	if err != nil {
		return err
	}
	defer ws.close()
	defer context.AfterFunc(ctx, ws.close)()

	patience := 45 * time.Second // for someone to find the TV's own remote and allow this
	for connected := false; ; {
		text, err := ws.read(patience)
		if err != nil {
			if !connected && s.link.get().Secret == "" {
				return errNotAllowed
			}
			return err
		}
		var event struct {
			Event string `json:"event"`
			Data  json.RawMessage
		}
		if json.Unmarshal(text, &event) != nil {
			continue
		}
		switch event.Event {
		case "ms.channel.connect":
			var data struct{ Token json.RawMessage }
			_ = json.Unmarshal(event.Data, &data)
			token := strings.Trim(string(data.Token), `"`)
			s.link.remember(func(t *TV) {
				if token != "" && token != "null" {
					t.Secret = token
				} else if t.Secret == "" {
					t.Secret = "allowed"
				}
			})
			connected, patience = true, 40*time.Second
			s.mu.Lock()
			s.ws = ws
			s.mu.Unlock()
			defer func() { s.mu.Lock(); s.ws = nil; s.mu.Unlock() }()
			s.link.ready(Abilities{Text: true, Channels: true, Hold: true, Replaces: true}, samsungApps)
			go keepAlive(ctx, ws)
			_ = ws.sendJSON(samsungEmit(map[string]any{"event": "ed.installedApp.get", "to": "host"}))
		case "ms.channel.unauthorized", "ms.channel.timeOut":
			if s.link.get().Secret != "" {
				return errForgotten
			}
			return errNotAllowed
		case "ed.installedApp.get":
			var data struct {
				Data []struct{ AppID, Name string }
			}
			_ = json.Unmarshal(event.Data, &data)
			apps := make([]App, 0, len(data.Data))
			for _, a := range data.Data {
				if a.AppID != "" && a.Name != "" {
					apps = append(apps, App{a.AppID, a.Name})
				}
			}
			if len(apps) > 0 {
				s.link.change(func(st *State) { st.Apps = favouritesFirst(apps) })
			}
		case "ms.remote.imeStart":
			s.mu.Lock()
			s.typed = false
			s.mu.Unlock()
			s.link.change(func(st *State) { st.Typing++ })
		}
	}
}

func samsungEmit(params map[string]any) map[string]any {
	return map[string]any{"method": "ms.channel.emit", "params": params}
}

func (s *samsungTV) control(params map[string]any) error {
	s.mu.Lock()
	ws := s.ws
	s.mu.Unlock()
	if ws == nil {
		return errNotConnected
	}
	return ws.sendJSON(map[string]any{"method": "ms.remote.control", "params": params})
}

func (s *samsungTV) press(cmd, key string) error {
	return s.control(map[string]any{"Cmd": cmd, "DataOfCmd": key, "Option": "false", "TypeOfRemote": "SendRemoteKey"})
}

func (s *samsungTV) key(name, how string) error {
	if name == "enter" { // the keyboard's Done
		return s.control(map[string]any{"TypeOfRemote": "SendInputEnd"})
	}
	key, ok := samsungKeys[name]
	if !ok {
		return errNoSuchKey
	}
	if how != "hold" {
		return s.press("Click", key)
	}
	if err := s.press("Press", key); err != nil {
		return err
	}
	time.Sleep(900 * time.Millisecond)
	return s.press("Release", key)
}

func (s *samsungTV) text(text string) error {
	s.mu.Lock()
	ws, first := s.ws, !s.typed
	s.typed = true
	s.mu.Unlock()
	if ws != nil && first { // some models want this before the first text
		_ = ws.sendJSON(samsungEmit(map[string]any{"event": "custom.remote.textReceived", "to": "broadcast"}))
	}
	return s.control(map[string]any{"Cmd": base64.StdEncoding.EncodeToString([]byte(text)), "DataOfCmd": "base64", "TypeOfRemote": "SendInputString"})
}

func (s *samsungTV) open(app string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for _, id := range strings.Split(app, ",") {
		if err := post(ctx, "http://"+hostPort(s.link.get().Host, samsungPort)+"/api/v2/applications/"+url.PathEscape(id)); err == nil {
			return nil
		}
	}
	return errors.New("The TV could not open that app. It may not be installed.")
}

func (s *samsungTV) touch(string, int, int) error { return errNoSuchKey }
func (s *samsungTV) off() error                   { return s.press("Click", "KEY_POWER") }

func post(ctx context.Context, address string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	response.Body.Close()
	if response.StatusCode >= 300 {
		return errors.New(response.Status)
	}
	return nil
}

// keepAlive notices a TV that went away without saying so.
func keepAlive(ctx context.Context, ws *socket) {
	for tick := time.NewTicker(12 * time.Second); ; {
		select {
		case <-ctx.Done():
			tick.Stop()
			return
		case <-tick.C:
			if ws.ping() != nil {
				tick.Stop()
				return
			}
		}
	}
}

var favourites = []string{"youtube", "netflix", "prime video", "disney+", "stan", "abc iview", "sbs on demand", "7plus", "9now", "10", "apple tv", "spotify", "kayo", "binge", "plex"}

func favouritesFirst(apps []App) []App {
	rank := func(a App) int {
		for i, f := range favourites {
			if strings.EqualFold(a.Name, f) || len(f) > 3 && strings.HasPrefix(strings.ToLower(a.Name), f) {
				return i
			}
		}
		return len(favourites)
	}
	slices.SortStableFunc(apps, func(x, y App) int {
		if d := rank(x) - rank(y); d != 0 {
			return d
		}
		return strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
	})
	return apps
}
