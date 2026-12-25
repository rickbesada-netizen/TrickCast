package remote

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Finding TVs. Each address on the home network is asked directly, because
// iPhones let apps send no broadcasts and Android hides its network list; a
// broadcast search runs beside it where it is allowed, for names and speed.

var client = &http.Client{
	Timeout:       5 * time.Second,
	Transport:     &http.Transport{Proxy: nil, TLSClientConfig: tvTLS(), DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func getJSON(ctx context.Context, address string, into any) error {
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
	return json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(into)
}

func isOpen(ctx context.Context, host, port string, patience time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", hostPort(host, port))
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// identify finds out what TV, if any, is at an address.
func identify(ctx context.Context, host string, patience time.Duration) (TV, bool) {
	ports := []string{androidPort, samsungPort, lgSecurePort, lgPort, rokuPort}
	open := make([]bool, len(ports))
	var all sync.WaitGroup
	for i, port := range ports {
		all.Go(func() { open[i] = isOpen(ctx, host, port, patience) })
	}
	all.Wait()
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	if open[0] {
		if t, err := identifyAndroid(ctx, host); err == nil {
			return t, true
		}
	}
	if open[1] {
		if info, err := askSamsung(ctx, host); err == nil && info.Device.Name != "" {
			return TV{ID: "samsung/" + orElse(info.Device.ID, host), Kind: "samsung", Host: host, Model: info.Device.Model, MAC: info.Device.MAC,
				Name: strings.TrimPrefix(info.Device.Name, "[TV] ")}, true
		}
	}
	if open[2] || open[3] {
		if ws, err := dialLG(ctx, host); err == nil {
			id, err := greetLG(ws)
			ws.close()
			if err == nil {
				return TV{ID: "lg/" + orElse(id, host), Kind: "lg", Host: host, Name: "LG TV"}, true
			}
		}
	}
	if open[4] {
		if info, err := askRoku(ctx, host); err == nil {
			return TV{ID: "roku/" + info.ID, Kind: "roku", Host: host, Model: info.Model, Name: orElse(info.Name, orElse(info.Friend, "Roku"))}, true
		}
	}
	return TV{}, false
}

func orElse(text, other string) string {
	if text == "" {
		return other
	}
	return text
}

func identifyAndroid(ctx context.Context, host string) (TV, error) {
	// The pairing port shows its certificate without wanting one of ours.
	conn, err := (&tls.Dialer{Config: tvTLS()}).DialContext(ctx, "tcp", hostPort(host, androidPairPort))
	if err != nil {
		return TV{}, err
	}
	defer conn.Close()
	name, mac := androidIdentity(conn.(*tls.Conn).ConnectionState().PeerCertificates[0])
	return TV{ID: "android/" + orElse(mac, host), Kind: "android", Host: host, Name: orElse(name, "Google TV"), MAC: mac}, nil
}

// ownAddresses are this device's own on home networks. Android lets nobody list
// them, but does say which one it would send from.
func ownAddresses() []net.IP {
	var mine []net.IP
	add := func(ip net.IP) {
		if ip = ip.To4(); ip == nil || !ip.IsPrivate() {
			return
		}
		for _, other := range mine {
			if other.Equal(ip) {
				return
			}
		}
		mine = append(mine, ip)
	}
	if conn, err := net.Dial("udp4", "192.0.2.1:9"); err == nil { // sends nothing
		add(conn.LocalAddr().(*net.UDPAddr).IP)
		conn.Close()
	}
	if list, err := net.InterfaceAddrs(); err == nil {
		for _, a := range list {
			if n, ok := a.(*net.IPNet); ok {
				add(n.IP)
			}
		}
	}
	return mine[:min(len(mine), 4)]
}

func (h *Hub) lookAgain() {
	select {
	case h.look <- struct{}{}:
	default:
	}
}

// search looks when asked, and every so often while someone is at the page.
func (h *Hub) search() {
	for {
		h.change(func(s *State) { s.Searching = true })
		h.searchOnce()
		h.change(func(s *State) { s.Searching = false })
		for due := false; !due; {
			select {
			case <-h.ctx.Done():
				return
			case <-h.look:
				due = true
			case <-time.After(45 * time.Second):
				h.mu.Lock() // once a TV is chosen and answering there is nothing to look for
				due = len(h.watchers) > 0 && h.now.Phase != "ready"
				h.mu.Unlock()
			}
		}
	}
}

func (h *Hub) searchOnce() {
	ctx, cancel := context.WithTimeout(h.ctx, 40*time.Second)
	defer cancel()
	var asked sync.Map
	var all sync.WaitGroup
	slots := make(chan struct{}, 48)
	ask := func(host string) {
		if _, before := asked.LoadOrStore(host, true); before {
			return
		}
		all.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if t, ok := identify(ctx, host, 900*time.Millisecond); ok {
				h.found(t)
			}
		})
	}
	h.mu.Lock()
	var known []string
	for _, t := range h.keep.TVs {
		if t.Host != "" {
			known = append(known, t.Host)
		}
	}
	h.mu.Unlock()
	for _, host := range known {
		ask(host)
	}
	h.broadcastSearch(ctx, ask)
	for _, ip := range ownAddresses() {
		for last := 1; last < 255; last++ {
			if byte(last) != ip[3] {
				ask(net.IPv4(ip[0], ip[1], ip[2], byte(last)).String())
			}
		}
	}
	all.Wait()
	h.nameLGs(ctx)
}

var searchTargets = []string{"roku:ecp", "urn:lge-com:service:webos-second-screen:1", "urn:samsung.com:device:RemoteControlReceiver:1", "urn:dial-multiscreen-org:service:dial:1"}

var descriptions sync.Map // of host: where a TV describes itself

// broadcastSearch is SSDP. It fails quietly where broadcasts are not allowed.
func (h *Hub) broadcastSearch(ctx context.Context, ask func(string)) {
	conn, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return
	}
	defer conn.Close()
	everyone := &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 1900}
	for _, target := range searchTargets {
		_, _ = conn.WriteTo([]byte("M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\nST: "+target+"\r\n\r\n"), everyone)
	}
	_ = conn.SetReadDeadline(time.Now().Add(1800 * time.Millisecond))
	buffer := make([]byte, 4096)
	for ctx.Err() == nil {
		n, from, err := conn.ReadFrom(buffer)
		if err != nil {
			return
		}
		ip := from.(*net.UDPAddr).IP
		if !ip.IsPrivate() {
			continue
		}
		for _, line := range bytes.Split(buffer[:n], []byte("\r\n")) {
			name, value, ok := strings.Cut(string(line), ":")
			if !ok || !strings.EqualFold(name, "location") {
				continue
			}
			value = strings.TrimSpace(value)
			// Only a page on the TV that answered.
			if u, err := url.Parse(value); err == nil && u.Scheme == "http" && u.Hostname() == ip.String() {
				descriptions.Store(ip.String(), value)
			}
		}
		ask(ip.String())
	}
}

// nameLGs finds the names people gave their LG TVs, told only in the description.
func (h *Hub) nameLGs(ctx context.Context) {
	h.mu.Lock()
	list := append([]TV(nil), h.keep.TVs...)
	h.mu.Unlock()
	for _, t := range list {
		where, ok := descriptions.Load(t.Host)
		if t.Kind != "lg" || !ok {
			continue
		}
		var about struct {
			Name string `xml:"device>friendlyName"`
		}
		if getXML(ctx, where.(string), &about) == nil && about.Name != "" {
			t.Name = strings.TrimPrefix(about.Name, "[LG] ")
			h.found(t)
		}
	}
}

func (h *Hub) add(host string) error {
	if net.ParseIP(host) == nil {
		return errors.New("Type an address with four numbers, like 192.168.1.50.")
	}
	ctx, cancel := context.WithTimeout(h.ctx, 12*time.Second)
	defer cancel()
	t, ok := identify(ctx, host, 3*time.Second)
	if !ok {
		return errors.New("No Google TV, Samsung, LG or Roku answered at " + host + ". Check that the TV is on.")
	}
	h.found(t)
	h.choose(t.ID)
	return nil
}

// wakeUp sends the packet that turns on a sleeping TV: to everyone, and to its
// last address, since iPhones allow only that.
func wakeUp(macs, host string) {
	conn, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return
	}
	defer conn.Close()
	targets := []net.IP{net.IPv4bcast, net.ParseIP(host)}
	for _, ip := range ownAddresses() {
		targets = append(targets, net.IPv4(ip[0], ip[1], ip[2], 255))
	}
	for _, text := range strings.Split(macs, ",") {
		mac, err := net.ParseMAC(text)
		if err != nil || len(mac) != 6 {
			continue
		}
		packet := append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat(mac, 16)...)
		for _, ip := range targets {
			if ip != nil {
				for _, port := range []int{9, 7} {
					_, _ = conn.WriteTo(packet, &net.UDPAddr{IP: ip, Port: port})
				}
			}
		}
	}
}
