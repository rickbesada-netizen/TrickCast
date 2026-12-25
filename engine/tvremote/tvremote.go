// Package tvremote is the TV remote for the phone apps (through gomobile): it
// runs the remote and says where its page is, for the app to show.
package tvremote

import "doubletake/internal/remote"

// Blaster is a phone's infrared light: on and off times in millionths of a
// second, separated by commas, at a carrier frequency.
type Blaster interface {
	Transmit(frequency int, pattern string) error
}

type Remote struct {
	hub *remote.Hub
	// Address is the page, for this device only.
	Address string
}

// Start opens the TVs remembered in folder. deviceName is what TVs show when
// they ask to allow this device; blaster is nil without an infrared light.
func Start(folder, deviceName string, blaster Blaster) (*Remote, error) {
	var light remote.Blaster
	if blaster != nil {
		light = blaster
	}
	hub := remote.New(folder, deviceName, light)
	address, err := hub.Serve()
	if err != nil {
		hub.Close()
		return nil, err
	}
	return &Remote{hub, address}, nil
}

func (r *Remote) Stop() { r.hub.Close() }
