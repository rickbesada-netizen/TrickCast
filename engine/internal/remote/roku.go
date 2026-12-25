package remote

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Roku players and TVs (External Control Protocol, documented by Roku).

var rokuPort = "8060" // changed by tests

var rokuKeys = map[string]string{
	"home": "Home", "back": "Back", "up": "Up", "down": "Down", "left": "Left", "right": "Right", "ok": "Select", "volup": "VolumeUp",
	"voldown": "VolumeDown", "mute": "VolumeMute", "power": "Power", "menu": "Info", "info": "Info", "play": "Play", "rewind": "Rev", "forward": "Fwd",
	"backspace": "Backspace", "enter": "Enter", "search": "Search", "chup": "ChannelUp", "chdown": "ChannelDown", "source": "InputTuner",
}

type rokuInfo struct {
	Vendor string `xml:"vendor-name"`
	Name   string `xml:"user-device-name"`
	Friend string `xml:"friendly-device-name"`
	Model  string `xml:"friendly-model-name"`
	ID     string `xml:"serial-number"`
	Wifi   string `xml:"wifi-mac"`
	Wired  string `xml:"ethernet-mac"`
	TV     bool   `xml:"is-tv"`
	Power  string `xml:"power-mode"`
}

func askRoku(ctx context.Context, host string) (rokuInfo, error) {
	var info rokuInfo
	err := getXML(ctx, "http://"+hostPort(host, rokuPort)+"/query/device-info", &info)
	if err == nil && info.ID == "" {
		err = errors.New("not a Roku")
	}
	return info, err
}

func getXML(ctx context.Context, address string, into any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return errors.New(response.Status)
	}
	return xml.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(into)
}

type rokuTV struct{ link *link }

func (r *rokuTV) run(ctx context.Context) error {
	for first := true; ; first = false {
		ask, cancel := context.WithTimeout(ctx, 5*time.Second)
		info, err := askRoku(ask, r.link.get().Host)
		cancel()
		if err != nil {
			return err
		}
		if first {
			r.link.remember(func(t *TV) {
				t.Model = info.Model
				var macs []string
				for _, m := range []string{info.Wired, info.Wifi} {
					if m != "" {
						macs = append(macs, m)
					}
				}
				t.MAC = strings.Join(macs, ",")
			})
			var list struct {
				Apps []struct {
					ID   string `xml:"id,attr"`
					Name string `xml:",chardata"`
				} `xml:"app"`
			}
			var apps []App
			if getXML(ctx, r.address("query/apps"), &list) == nil {
				for _, a := range list.Apps {
					apps = append(apps, App{a.ID, a.Name})
				}
			}
			r.link.ready(Abilities{Text: true, Channels: info.TV}, favouritesFirst(apps))
		}
		r.link.change(func(s *State) { s.Asleep = info.Power != "" && info.Power != "PowerOn" })
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Second):
		}
	}
}

func (r *rokuTV) address(path string) string {
	return "http://" + hostPort(r.link.get().Host, rokuPort) + "/" + path
}

func (r *rokuTV) send(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	err := post(ctx, r.address(path))
	if err != nil && strings.HasPrefix(err.Error(), "403") {
		return errors.New("This Roku blocks remotes. On it, open Settings, System, Advanced system settings, Control by mobile apps, and set Network access to Enabled.")
	}
	return err
}

func (r *rokuTV) key(name, _ string) error {
	key, ok := rokuKeys[name]
	if !ok {
		return errNoSuchKey
	}
	return r.send("keypress/" + key)
}

func (r *rokuTV) text(text string) error {
	for _, c := range text {
		if err := r.send("keypress/Lit_" + url.PathEscape(string(c))); err != nil {
			return err
		}
	}
	return nil
}

func (r *rokuTV) open(app string) error        { return r.send("launch/" + url.PathEscape(app)) }
func (r *rokuTV) touch(string, int, int) error { return errNoSuchKey }
func (r *rokuTV) off() error                   { return r.key("power", "") }
