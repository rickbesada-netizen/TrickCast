package remote

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// tvTLS talks to TVs, whose certificates are home-made and whose oldest models
// know only old ciphers. The TV is on the same network and pairing is what
// vouches for it, so nothing is checked here.
func tvTLS() *tls.Config {
	var suites []uint16
	for _, s := range append(tls.CipherSuites(), tls.InsecureCipherSuites()...) {
		suites = append(suites, s.ID)
	}
	return &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS10, CipherSuites: suites}
}

// socket is a small WebSocket client: text messages out, whole messages in.
type socket struct {
	conn    net.Conn
	in      *bufio.Reader
	writing sync.Mutex
}

const biggestMessage = 16 << 20

func dialSocket(ctx context.Context, address string) (*socket, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var conn net.Conn
	switch u.Scheme {
	case "ws":
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", u.Host)
	case "wss":
		conn, err = (&tls.Dialer{Config: tvTLS()}).DialContext(ctx, "tcp", u.Host)
	default:
		return nil, errors.New("not a WebSocket address: " + address)
	}
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(6 * time.Second))
	key := make([]byte, 16)
	_, _ = rand.Read(key)
	_, err = fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		u.RequestURI(), u.Host, base64.StdEncoding.EncodeToString(key))
	if err != nil {
		conn.Close()
		return nil, err
	}
	in := bufio.NewReader(conn)
	response, err := http.ReadResponse(in, &http.Request{Method: "GET"})
	if err != nil {
		conn.Close()
		return nil, err
	}
	if response.StatusCode != http.StatusSwitchingProtocols {
		conn.Close()
		return nil, fmt.Errorf("the TV answered %s", response.Status)
	}
	_ = conn.SetDeadline(time.Time{})
	return &socket{conn: conn, in: in}, nil
}

func (s *socket) close() { _ = s.conn.Close() }

func (s *socket) frame(kind byte, data []byte) error {
	head := []byte{0x80 | kind}
	switch n := len(data); {
	case n < 126:
		head = append(head, 0x80|byte(n))
	case n < 1<<16:
		head = binary.BigEndian.AppendUint16(append(head, 0x80|126), uint16(n))
	default:
		head = binary.BigEndian.AppendUint64(append(head, 0x80|127), uint64(n))
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	out := append(head, mask[:]...)
	for i, b := range data {
		out = append(out, b^mask[i%4])
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := s.conn.Write(out)
	return err
}

func (s *socket) send(text string) error { return s.frame(1, []byte(text)) }

func (s *socket) sendJSON(v any) error {
	text, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.frame(1, text)
}

func (s *socket) ping() error { return s.frame(9, nil) }

// read waits for the next message, for at most patience of silence. An answered
// ping ends a silence.
func (s *socket) read(patience time.Duration) ([]byte, error) {
	var message []byte
	for {
		_ = s.conn.SetReadDeadline(time.Now().Add(patience))
		var head [2]byte
		if _, err := io.ReadFull(s.in, head[:]); err != nil {
			return nil, err
		}
		size := uint64(head[1] & 0x7f)
		switch size {
		case 126:
			var n [2]byte
			if _, err := io.ReadFull(s.in, n[:]); err != nil {
				return nil, err
			}
			size = uint64(binary.BigEndian.Uint16(n[:]))
		case 127:
			var n [8]byte
			if _, err := io.ReadFull(s.in, n[:]); err != nil {
				return nil, err
			}
			size = binary.BigEndian.Uint64(n[:])
		}
		if size > biggestMessage || uint64(len(message))+size > biggestMessage {
			return nil, errors.New("the TV sent too much at once")
		}
		var mask [4]byte
		if head[1]&0x80 != 0 {
			if _, err := io.ReadFull(s.in, mask[:]); err != nil {
				return nil, err
			}
		}
		data := make([]byte, size)
		if _, err := io.ReadFull(s.in, data); err != nil {
			return nil, err
		}
		if head[1]&0x80 != 0 {
			for i := range data {
				data[i] ^= mask[i%4]
			}
		}
		switch head[0] & 0x0f {
		case 0, 1, 2:
			message = append(message, data...)
			if head[0]&0x80 != 0 {
				return message, nil
			}
		case 8:
			_ = s.frame(8, nil)
			return nil, io.EOF
		case 9:
			if err := s.frame(10, data); err != nil {
				return nil, err
			}
		}
	}
}
