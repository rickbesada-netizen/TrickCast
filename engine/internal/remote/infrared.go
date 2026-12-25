package remote

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Infrared, for TVs without a network, from Android phones that have the
// light for it. The codes are the ones most remotes of each brand agree on in
// github.com/Lucaslhm/Flipper-IRDB (public domain).

// Blaster flashes the phone's infrared light: on and off times in millionths of
// a second, separated by commas, at a carrier frequency.
type Blaster interface {
	Transmit(frequency int, pattern string) error
}

type irBrand struct {
	name     string
	protocol string
	address  uint32
	codes    map[string]uint32
}

var irNames = []string{"power", "volup", "voldown", "mute", "chup", "chdown", "up", "down", "left", "right", "ok", "back", "home", "menu", "source"}

const none = 0xffffffff

func irCodes(codes ...uint32) map[string]uint32 {
	m := map[string]uint32{}
	for i, c := range codes {
		if c != none {
			m[irNames[i]] = c
		}
	}
	return m
}

var irBrands = []irBrand{ // in the order of irNames
	{"Hisense", "necext", 0xBF00, irCodes(0xF20D, 0xBB44, 0xBC43, 0xF10E, 0xB54A, 0xB44B, 0xE916, 0xE817, 0xE619, 0xE718, 0xEA15, 0xB748, 0xDF20, 0xEB14, 0xED12)},
	{"Kogan", "nec", 0x40, irCodes(0x12, 0x1A, 0x1E, 0x10, 0x1B, 0x1F, 0x19, 0x1D, 0x46, 0x47, 0x89, 0x40, none, 0x5B, 0x0F)},
	{"LG", "nec", 0x04, irCodes(0x08, 0x02, 0x03, 0x09, 0x00, 0x01, 0x40, 0x41, 0x07, 0x06, 0x44, 0x28, 0x7C, 0x43, 0x0B)},
	{"Panasonic", "kaseikyo", 0x200280, irCodes(0x3D0, 0x200, 0x210, 0x320, 0x340, 0x350, 0x0A0, 0x0B0, 0x0E0, 0x0F0, 0x090, 0x140, none, 0x120, 0x050)},
	{"Philips", "rc6", 0, irCodes(0x0C, 0x10, 0x11, 0x0D, 0x20, 0x21, 0x58, 0x59, 0x5A, 0x5B, 0x5C, 0x0A, 0x54, 0xBF, 0x38)},
	{"Samsung", "samsung", 0x07, irCodes(0x02, 0x07, 0x0B, 0x0F, 0x12, 0x10, 0x60, 0x61, 0x65, 0x62, 0x68, 0x58, 0x79, 0x1A, 0x01)},
	{"Sharp", "necext", 0x7F00, irCodes(0xF50A, 0xE11E, 0xA05F, 0xAF50, 0xE01F, 0xA35C, 0xA15E, 0xA956, 0xA45B, 0xA758, 0xA55A, none, none, 0xA857, 0xAC53)},
	{"Soniq", "necext", 0xDD72, irCodes(0xF10E, 0xB649, 0xBC43, 0xE51A, 0xAE51, 0xB24D, 0xBB44, 0xE21D, 0xE31C, 0xB748, 0xA35C, 0xB847, none, 0xFC03, 0xE11E)},
	{"Sony", "sirc", 0x01, irCodes(0x15, 0x12, 0x13, 0x14, 0x10, 0x11, 0x74, 0x75, 0x34, 0x33, 0x65, 0x9723, 0x60, 0x60, 0x25)},
	{"TCL", "rca", 0x0F, irCodes(0x54, 0xF4, 0x74, 0xFC, 0xB4, 0x34, 0x9A, 0x1A, 0x6A, 0xEA, 0x2F, 0xE4, 0x10, 0xF3, 0xC5)},
	{"TCL Google TV", "necext", 0xC7EA, irCodes(0xE817, 0xF00F, 0xEF10, 0xDF20, none, none, 0xE619, 0xCC33, 0xE11E, 0xD22D, 0xD52A, 0x9966, 0xFC03, none, none)},
	{"Toshiba", "nec", 0x40, irCodes(0x12, 0x1A, 0x1E, 0x10, 0x1B, 0x1F, 0x19, 0x1D, 0x42, 0x40, 0x21, 0x64, none, 0x5B, 0x0F)},
	{"Vizio", "nec", 0x04, irCodes(0x08, 0x02, 0x03, 0x09, 0x00, 0x01, 0x45, 0x46, 0x47, 0x48, 0x44, 0x4A, 0x2D, 0x4F, 0x2F)},
}

func irBrandNames() []string {
	var names []string
	for _, b := range irBrands {
		names = append(names, b.name)
	}
	return names
}

type infraredTV struct {
	link   *link
	brand  irBrand
	toggle uint32
}

func newInfrared(l *link) (*infraredTV, error) {
	at := slices.IndexFunc(irBrands, func(b irBrand) bool { return b.name == l.get().Model })
	if at < 0 {
		return nil, errors.New("TrickCast has no infrared codes for this brand.")
	}
	return &infraredTV{link: l, brand: irBrands[at]}, nil
}

func (i *infraredTV) run(ctx context.Context) error {
	if i.link.hub.blaster == nil {
		return errors.New("This device has no infrared light. Use the phone you added this TV on.")
	}
	i.link.ready(Abilities{Channels: true, OnlyKeys: true}, nil)
	<-ctx.Done()
	return ctx.Err()
}

func (i *infraredTV) key(name, _ string) error {
	code, ok := i.brand.codes[name]
	if !ok {
		return errNoSuchKey
	}
	if i.link.hub.blaster == nil {
		return errNotConnected
	}
	frequency, times := irPattern(i.brand.protocol, i.brand.address, code, i.toggle)
	i.toggle ^= 1
	text := make([]string, len(times))
	for n, t := range times {
		text[n] = strconv.Itoa(t)
	}
	if err := i.link.hub.blaster.Transmit(frequency, strings.Join(text, ",")); err != nil {
		return fmt.Errorf("The phone could not send that: %w", err)
	}
	return nil
}

func (i *infraredTV) text(string) error            { return errNoSuchKey }
func (i *infraredTV) open(string) error            { return errNoSuchKey }
func (i *infraredTV) touch(string, int, int) error { return errNoSuchKey }
func (i *infraredTV) off() error                   { return i.key("power", "") }

// irPattern is one press: how long the light is on, off, on and so on.
func irPattern(protocol string, address, code, toggle uint32) (frequency int, times []int) {
	// spaced adds bits, lowest first, told apart by the length of the gap.
	spaced := func(value uint32, bits, on, zero, one int) {
		for n := range bits {
			gap := zero
			if value>>n&1 == 1 {
				gap = one
			}
			times = append(times, on, gap)
		}
	}
	finish := func(on, gap, repeats int) {
		times = append(times, on, gap)
		once := slices.Clone(times)
		for range repeats {
			times = append(times, once...)
		}
	}
	switch protocol {
	case "nec", "necext":
		if protocol == "nec" {
			address |= (^address & 0xff) << 8
			code |= (^code & 0xff) << 8
		}
		times = []int{9000, 4500}
		spaced(address|code<<16, 32, 560, 560, 1690)
		times = append(times, 560, 40000)
		return 38000, times
	case "samsung":
		times = []int{4500, 4500}
		spaced(address|address<<8|code<<16|(^code&0xff)<<24, 32, 550, 550, 1650)
		finish(550, 47000, 1)
		return 38000, times
	case "sirc": // the length of the light tells bits apart; a TV wants it three times
		device, bits := address, 5
		if code > 0xff { // a key that belongs to another device number
			device, bits = code>>8, 8
			code &= 0xff
		}
		value, total := code|device<<7, 7+bits
		times = []int{2400, 600}
		length := 3000
		for n := range total {
			on := 600
			if value>>n&1 == 1 {
				on = 1200
			}
			times = append(times, on, 600)
			length += on + 600
		}
		times[len(times)-1] += 45000 - length
		once := slices.Clone(times)
		times = append(append(times, once...), once...)
		return 40000, times
	case "kaseikyo":
		vendor, group, sub := address>>8, address>>4&0xf, address&0xf
		data := [6]uint32{vendor & 0xff, vendor >> 8 & 0xff}
		check := data[0] ^ data[1]
		data[2] = (check^check>>4)&0xf | group<<4
		data[3] = sub | code&0xf<<4
		data[4] = code >> 4 & 0x3f
		data[5] = data[2] ^ data[3] ^ data[4]
		times = []int{3456, 1728}
		for _, b := range data {
			spaced(b, 8, 432, 432, 1296)
		}
		finish(432, 74000, 1)
		return 37000, times
	case "rca":
		times = []int{4000, 4000}
		spaced(address|code<<4|(^address&0xf)<<12|(^code&0xff)<<16, 24, 500, 1000, 2000)
		finish(500, 8000, 1)
		return 38000, times
	case "rc6": // light first for one, gap first for zero; the toggle bit is twice as long
		const unit = 444
		level := func(on bool, length int) {
			if last := len(times) - 1; (last%2 == 0) == on && last >= 0 {
				times[last] += length
			} else {
				times = append(times, length)
			}
		}
		level(true, 6*unit)
		level(false, 2*unit)
		bit := func(one bool, length int) { level(one, length); level(!one, length) }
		bit(true, unit)
		for range 3 {
			bit(false, unit)
		}
		bit(toggle == 1, 2*unit)
		for n := 15; n >= 0; n-- {
			bit((address<<8|code)>>n&1 == 1, unit)
		}
		if len(times)%2 == 1 {
			times = append(times, 0)
		}
		times[len(times)-1] += 80000
		return 36000, times
	}
	return 0, nil
}
