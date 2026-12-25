package remote

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"strings"
	"sync"
	"time"
)

// Google TV and Android TV, version 2 of their remote protocol, as worked out by
// github.com/tronikos/androidtvremote2 and those it credits.

var ( // changed by tests
	androidPort     = "6466"
	androidPairPort = "6467"
)

const (
	canPing = 1 << iota
	canKey
	canIME
	canVoice
	_
	canPower
	canVolume
	_
	_
	canLink
)

var androidKeys = map[string]uint64{
	"home": 3, "back": 4, "up": 19, "down": 20, "left": 21, "right": 22, "ok": 23, "volup": 24, "voldown": 25, "mute": 164,
	"power": 26, "backspace": 67, "enter": 66, "menu": 176, "search": 84, "play": 85, "rewind": 89, "forward": 90,
	"next": 87, "previous": 88, "chup": 166, "chdown": 167, "info": 165, "guide": 172, "source": 178,
	"0": 7, "1": 8, "2": 9, "3": 10, "4": 11, "5": 12, "6": 13, "7": 14, "8": 15, "9": 16,
}

var androidApps = []App{
	{"https://www.youtube.com", "YouTube"}, {"https://www.netflix.com/title", "Netflix"}, {"https://app.primevideo.com", "Prime Video"},
	{"https://www.disneyplus.com", "Disney+"}, {"https://tv.apple.com", "Apple TV"}, {"spotify://", "Spotify"}, {"plex://", "Plex"},
	{"https://iview.abc.net.au", "ABC iview"}, {"seven://", "7plus"}, {"tenplay://", "10"}, {"market://launch?id=org.xbmc.kodi", "Kodi"},
}

type androidTV struct {
	link *link

	mu      sync.Mutex
	conn    net.Conn
	active  uint64
	counter uint64
	field   uint64
	voice   chan uint64 // waiting for the TV to open its microphone
	session uint64
	pending []byte
	talking bool
}

func (a *androidTV) certificate() (tls.Certificate, error) {
	a.link.hub.certOnce.Lock()
	defer a.link.hub.certOnce.Unlock()
	saved := a.link.hub.secret("android-certificate")
	if saved == "" {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return tls.Certificate{}, err
		}
		about := &x509.Certificate{
			SerialNumber: big.NewInt(1000), Subject: pkix.Name{CommonName: "trickcast"}, DNSNames: []string{"trickcast"},
			NotBefore: time.Now().Add(-24 * time.Hour), NotAfter: time.Now().AddDate(20, 0, 0), IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true,
		}
		der, err := x509.CreateCertificate(rand.Reader, about, about, &key.PublicKey, key)
		if err != nil {
			return tls.Certificate{}, err
		}
		saved = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})) +
			string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
		a.link.hub.keepSecret("android-certificate", saved)
	}
	return tls.X509KeyPair([]byte(saved), []byte(saved))
}

func (a *androidTV) dial(ctx context.Context, port string) (*tls.Conn, tls.Certificate, error) {
	cert, err := a.certificate()
	if err != nil {
		return nil, cert, err
	}
	config := tvTLS()
	config.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &cert, nil }
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	conn, err := (&tls.Dialer{Config: config}).DialContext(ctx, "tcp", hostPort(a.link.get().Host, port))
	if err != nil {
		return nil, cert, err
	}
	return conn.(*tls.Conn), cert, nil
}

func hostPort(host, port string) string {
	if h, _, err := net.SplitHostPort(host); err == nil { // tests give a port of their own
		host = h
	}
	return net.JoinHostPort(host, port)
}

func writeMessage(w io.Writer, m message) error {
	_, err := w.Write(append(binary.AppendUvarint(nil, uint64(len(m))), m...))
	return err
}

func readMessage(r *bufio.Reader) (fields, error) {
	size, err := binary.ReadUvarint(r)
	if err != nil {
		return fields{}, err
	}
	if size > 1<<20 {
		return fields{}, errBadMessage
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return fields{}, err
	}
	return parse(data)
}

// androidIdentity reads a TV's name and hardware address from its certificate.
func androidIdentity(cert *x509.Certificate) (name, mac string) {
	common := strings.Split(cert.Subject.CommonName, "/")
	mac = common[len(common)-1]
	if len(common) > 1 {
		name = common[len(common)-2]
	}
	for _, n := range cert.Subject.Names {
		if n.Type.String() == "2.5.4.46" { // dnQualifier, on older TVs
			parts := strings.Split(fmt.Sprint(n.Value), "/")
			name = parts[len(parts)-1]
		}
	}
	if _, err := net.ParseMAC(mac); err != nil {
		mac = ""
	}
	return name, mac
}

func outer() message { return message{}.number(1, 2).number(2, 200) }

func hexadecimal() message { return message{}.number(1, 3).number(2, 6) }

// pair has the TV show a code and proves to it that the user typed that code.
func (a *androidTV) pair(ctx context.Context) error {
	conn, cert, err := a.dial(ctx, androidPairPort)
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	in := bufio.NewReader(conn)
	// step sends one message and waits for the TV's matching answer.
	step := func(m message, answer int) error {
		_ = conn.SetDeadline(time.Now().Add(12 * time.Second))
		if err := writeMessage(conn, m); err != nil {
			return err
		}
		got, err := readMessage(in)
		if err != nil {
			return err
		}
		if got.numbers[2] != 200 || !got.has(answer) {
			return errWrongCode
		}
		return nil
	}
	name := a.link.hub.deviceName
	if err := step(outer().bytes(10, message{}.text(1, "atvremote").text(2, name)), 11); err != nil {
		return err
	}
	if err := step(outer().bytes(20, message{}.bytes(1, hexadecimal()).number(3, 1)), 20); err != nil {
		return err
	}
	if err := step(outer().bytes(30, message{}.bytes(1, hexadecimal()).number(2, 1)), 31); err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Time{})
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return err
	}
	ours, ok := leaf.PublicKey.(*rsa.PublicKey)
	theirs, ok2 := conn.ConnectionState().PeerCertificates[0].PublicKey.(*rsa.PublicKey)
	if !ok || !ok2 {
		return errors.New("This TV pairs in a way TrickCast does not know.")
	}
	var sum []byte
	for { // the code carries its own check, so a typing mistake never reaches the TV
		code, err := a.link.askCode(ctx, "Type the 6 letters and numbers shown on the TV.")
		if err != nil {
			return err
		}
		raw, err := hex.DecodeString(strings.ReplaceAll(strings.TrimSpace(code), " ", ""))
		if err == nil && len(raw) == 3 {
			if sum = pairingSecret(ours, theirs, raw[1:]); sum[0] == raw[0] {
				break
			}
		}
		a.link.change(func(s *State) { s.Error = errWrongCode.Error() })
	}
	return step(outer().bytes(40, message{}.bytes(1, sum)), 41)
}

func pairingSecret(client, server *rsa.PublicKey, code []byte) []byte {
	h := sha256.New()
	for _, k := range []*rsa.PublicKey{client, server} {
		h.Write(k.N.Bytes())
		h.Write(big.NewInt(int64(k.E)).Bytes())
	}
	h.Write(code)
	return h.Sum(nil)
}

func (a *androidTV) run(ctx context.Context) error {
	if a.link.get().Secret == "" {
		if err := a.pair(ctx); err != nil {
			return err
		}
		a.link.remember(func(t *TV) { t.Secret = "paired" })
	}
	conn, _, err := a.dial(ctx, androidPort)
	if err != nil {
		return a.refused(err)
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	name, mac := androidIdentity(conn.ConnectionState().PeerCertificates[0])
	a.link.remember(func(t *TV) {
		if mac != "" {
			t.MAC = mac
		}
		if t.Name == "" || t.Name == t.Host {
			t.Name = name
		}
	})
	a.mu.Lock()
	a.conn, a.counter, a.field, a.talking = conn, 0, 0, false
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.conn = nil; a.mu.Unlock() }()

	in := bufio.NewReader(conn)
	heard := false
	for {
		_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second)) // it pings every 5
		got, err := readMessage(in)
		if err != nil {
			if !heard {
				return a.refused(err)
			}
			return err
		}
		heard = true
		if err := a.handle(got); err != nil {
			return err
		}
	}
}

// refused turns the TV rejecting our certificate into a fresh pairing.
func (a *androidTV) refused(err error) error {
	var alert tls.AlertError
	if errors.As(err, &alert) || strings.Contains(err.Error(), "remote error: tls") {
		return errForgotten
	}
	return err
}

func (a *androidTV) handle(got fields) error {
	switch {
	case got.has(1): // what the TV can do
		about := got.inside(1)
		a.mu.Lock()
		a.active = about.numbers[1] & (canPing | canKey | canIME | canVoice | canPower | canVolume | canLink)
		active := a.active
		a.mu.Unlock()
		device := about.inside(2)
		a.link.remember(func(t *TV) { t.Model = strings.TrimSpace(string(device.parts[2]) + " " + string(device.parts[1])) })
		return a.write(message{}.bytes(1, message{}.number(1, active).
			bytes(2, message{}.number(3, 1).text(4, "1").text(5, "atvremote").text(6, "1.0.0"))))
	case got.has(2):
		a.mu.Lock()
		active := a.active
		a.mu.Unlock()
		return a.write(message{}.bytes(2, message{}.number(1, active)))
	case got.has(8):
		return a.write(message{}.bytes(9, message{}.number(1, got.inside(8).numbers[1])))
	case got.has(20): // which app is open, and its text field
		inject := got.inside(20)
		a.mu.Lock()
		a.counter, a.field = inject.inside(1).numbers[1], inject.inside(2).numbers[1]
		a.mu.Unlock()
	case got.has(21):
		edit := got.inside(21)
		a.mu.Lock()
		if a.counter == 0 {
			a.counter = edit.numbers[1]
		}
		if a.field == 0 {
			a.field = edit.numbers[2]
		}
		a.mu.Unlock()
	case got.has(22):
		show := got.inside(22)
		if show.has(2) {
			a.mu.Lock()
			a.field = show.inside(2).numbers[1]
			a.mu.Unlock()
			a.link.change(func(s *State) { s.Typing++ })
		}
	case got.has(30):
		a.mu.Lock()
		if a.voice != nil {
			select {
			case a.voice <- got.inside(30).numbers[1]:
			default:
			}
		}
		a.mu.Unlock()
	case got.has(40):
		a.mu.Lock()
		voice := a.active&canVoice != 0
		a.mu.Unlock()
		on := got.inside(40).numbers[1] != 0
		a.link.ready(Abilities{Text: true, Voice: voice, Channels: true, Hold: true}, androidApps)
		a.link.change(func(s *State) { s.Asleep = !on })
	case got.has(50):
		v := got.inside(50)
		a.link.change(func(s *State) {
			s.Volume = &Volume{Level: int(v.numbers[7]), Max: int(v.numbers[6]), Muted: v.numbers[8] != 0}
		})
	}
	return nil
}

func (a *androidTV) write(m message) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.conn == nil {
		return errNotConnected
	}
	_ = a.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return writeMessage(a.conn, m)
}

func (a *androidTV) key(name, how string) error {
	code, ok := androidKeys[name]
	if !ok {
		return errNoSuchKey
	}
	press := func(direction uint64) error {
		return a.write(message{}.bytes(10, message{}.number(1, code).number(2, direction)))
	}
	if how != "hold" {
		return press(3)
	}
	if err := press(1); err != nil {
		return err
	}
	time.Sleep(900 * time.Millisecond)
	return press(2)
}

func (a *androidTV) text(text string) error {
	a.mu.Lock()
	counter, field := a.counter, a.field
	a.mu.Unlock()
	size := uint64(len([]rune(text)))
	return a.write(message{}.bytes(21, message{}.number(1, counter).number(2, field).
		bytes(3, message{}.number(1, 1).bytes(2, message{}.number(1, size).number(2, size).text(3, text)))))
}

func (a *androidTV) open(app string) error {
	return a.write(message{}.bytes(90, message{}.text(1, app)))
}

func (a *androidTV) touch(string, int, int) error { return errNoSuchKey }

// The TV wants its microphone sound in pieces of 8 to 20 KB: 16-bit, mono, 8 kHz.
const (
	leastVoice = 8 << 10
	mostVoice  = 20 << 10
)

func (a *androidTV) voiceStart(ctx context.Context) error {
	waiting := make(chan uint64, 1)
	a.mu.Lock()
	if a.talking || a.voice != nil {
		a.mu.Unlock()
		return errors.New("The TV is already listening.")
	}
	a.voice = waiting
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.voice = nil; a.mu.Unlock() }()
	if err := a.key("search", ""); err != nil {
		return err
	}
	select {
	case session := <-waiting:
		if err := a.write(message{}.bytes(30, message{}.number(1, session))); err != nil {
			return err
		}
		a.mu.Lock()
		a.session, a.talking, a.pending = session, true, nil
		a.mu.Unlock()
		return nil
	case <-time.After(3 * time.Second):
		return errors.New("The TV did not start listening. Its search may still have opened; you can type there instead.")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *androidTV) voiceSound(sound []byte) error {
	a.mu.Lock()
	if !a.talking {
		a.mu.Unlock()
		return errNotConnected
	}
	a.pending = append(a.pending, sound...)
	var pieces [][]byte
	for len(a.pending) >= leastVoice {
		n := min(len(a.pending), mostVoice)
		pieces = append(pieces, bytes.Clone(a.pending[:n]))
		a.pending = a.pending[n:]
	}
	session := a.session
	a.mu.Unlock()
	return a.sendVoice(session, pieces)
}

func (a *androidTV) sendVoice(session uint64, pieces [][]byte) error {
	for _, piece := range pieces {
		if err := a.write(message{}.bytes(31, message{}.number(1, session).bytes(2, piece))); err != nil {
			return err
		}
	}
	return nil
}

func (a *androidTV) voiceEnd() error {
	a.mu.Lock()
	if !a.talking {
		a.mu.Unlock()
		return nil
	}
	a.talking = false
	session, rest := a.session, a.pending
	a.pending = nil
	a.mu.Unlock()
	if len(rest) > 0 {
		if err := a.sendVoice(session, [][]byte{append(rest, make([]byte, max(0, leastVoice-len(rest)))...)}); err != nil {
			return err
		}
	}
	return a.write(message{}.bytes(32, message{}.number(1, session)))
}

func (a *androidTV) off() error { return a.key("power", "") }
