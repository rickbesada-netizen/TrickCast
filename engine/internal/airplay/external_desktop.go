package airplay

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/grandcat/zeroconf"
)

// TrickCast's addition to doubletake: what its Windows app borrows.

// CastDevice is a Google Cast receiver found on the network.
type CastDevice struct {
	Name, IP, ID, Model string
	Port                int
	Screen              bool // it has one: not a speaker
}

// BrowseCastDevices reports Google Cast receivers until ctx ends.
func BrowseCastDevices(ctx context.Context, onDevice func(CastDevice)) error {
	ifaces, traffic, err := airPlayMDNSInterfaces()
	if err != nil {
		return err
	}
	if len(ifaces) == 0 {
		return errNoAirPlayMDNSInterfaces
	}
	resolver, err := zeroconf.NewResolver(zeroconf.SelectIfaces(ifaces), zeroconf.SelectIPTraffic(traffic))
	if err != nil {
		return err
	}
	entries := make(chan *zeroconf.ServiceEntry, 16)
	if err := resolver.Browse(ctx, "_googlecast._tcp", "local.", entries); err != nil {
		return err
	}
	zones := make(map[int]string, len(ifaces))
	for _, iface := range ifaces {
		zones[iface.Index] = iface.Name
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case entry, ok := <-entries:
			if !ok {
				return errors.New("the search stopped")
			}
			if device := parseCastEntry(entry, zones); device != nil {
				onDevice(*device)
			}
		}
	}
}

func parseCastEntry(entry *zeroconf.ServiceEntry, zones map[int]string) *CastDevice {
	found := parseServiceEntry(entry, zones)
	if found == nil {
		return nil
	}
	txt := parseTXT(entry.Text)
	device := &CastDevice{Name: txt["fn"], IP: found.IP, Port: found.Port, ID: txt["id"], Model: txt["md"], Screen: true}
	if device.Name == "" {
		device.Name = found.Name
	}
	var abilities int
	if _, err := fmt.Sscan(txt["ca"], &abilities); err == nil {
		device.Screen = abilities&1 != 0
	}
	return device
}

// StartDesktopVideo captures this computer's main screen as H.264.
func StartDesktopVideo(ctx context.Context, width, height, fps, kbps int) (*ScreenCapture, error) {
	if openNativeVideo == nil {
		return nil, errors.New("this build cannot capture the screen")
	}
	return openNativeVideo(ctx, ctx, CaptureConfig{
		FPS: fps, Bitrate: kbps, VideoCodec: VideoCodecH264, MaxWidth: width, MaxHeight: height, ShowCursor: true,
	}, false)
}

// OpenDesktopSound records what this computer plays, as 44.1 kHz stereo s16le.
func OpenDesktopSound(ctx context.Context) (read func() ([]byte, time.Time, error), stop func(), err error) {
	if openNativeMonitor == nil {
		return nil, nil, errors.New("this build cannot record the computer's sound")
	}
	input, err := openNativeMonitor(ctx)
	if err != nil {
		return nil, nil, err
	}
	return func() ([]byte, time.Time, error) {
		block, err := input.read()
		return block.samples, block.pts, err
	}, input.close, nil
}
