// Package gcast speaks Google Cast from the sender's side: the control channel
// (this file), screen mirroring (mirror.go, rtp.go) and media playback (media.go).
package gcast

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

const (
	nsConnection = "urn:x-cast:com.google.cast.tp.connection"
	nsHeartbeat  = "urn:x-cast:com.google.cast.tp.heartbeat"
	nsReceiver   = "urn:x-cast:com.google.cast.receiver"
	nsMedia      = "urn:x-cast:com.google.cast.media"
	nsWebRTC     = "urn:x-cast:com.google.cast.webrtc"

	senderID   = "sender-0"
	platformID = "receiver-0"

	maxMessage = 1 << 20
	pingEvery  = 5 * time.Second
	// A receiver that has said nothing, not even PONG, for this long is gone.
	silenceLimit = 20 * time.Second
)

type object = map[string]any

var errChannelClosed = errors.New("the TV closed the connection")

type message struct {
	source, destination, namespace, payload string
}

// encode writes a CastMessage (a six-field protobuf) with its length in front.
func (m message) encode() []byte {
	body := []byte{1 << 3, 0} // protocol_version = CASTV2_1_0
	for i, text := range []string{m.source, m.destination, m.namespace} {
		body = append(body, byte((i+2)<<3|2))
		body = binary.AppendUvarint(body, uint64(len(text)))
		body = append(body, text...)
	}
	body = append(body, 5<<3, 0, 6<<3|2) // payload_type = STRING, payload_utf8
	body = binary.AppendUvarint(body, uint64(len(m.payload)))
	body = append(body, m.payload...)
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...)
}

func decodeMessage(body []byte) (message, error) {
	var m message
	bad := errors.New("malformed Cast message")
	for len(body) > 0 {
		key, n := binary.Uvarint(body)
		if n <= 0 {
			return m, bad
		}
		body = body[n:]
		switch key & 7 {
		case 0:
			_, n = binary.Uvarint(body)
			if n <= 0 {
				return m, bad
			}
			body = body[n:]
		case 2:
			size, n := binary.Uvarint(body)
			if n <= 0 || size > uint64(len(body)-n) {
				return m, bad
			}
			text := string(body[n : n+int(size)])
			body = body[n+int(size):]
			switch key >> 3 {
			case 2:
				m.source = text
			case 3:
				m.destination = text
			case 4:
				m.namespace = text
			case 6:
				m.payload = text
			}
		default:
			return m, bad
		}
	}
	return m, nil
}

type waitKey struct {
	field  string
	number int
}

// channel is one TLS connection to a receiver.
type channel struct {
	conn    net.Conn
	writeMu sync.Mutex

	mu        sync.Mutex
	nextID    int
	waiting   map[waitKey]chan object
	connected map[string]bool

	onMessage func(namespace, source string, payload object)
	closed    chan struct{}
	closeOnce sync.Once
}

func dial(ctx context.Context, host string, port int, onMessage func(namespace, source string, payload object)) (*channel, error) {
	dialer := tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 8 * time.Second},
		// Cast receivers present self-signed certificates that change daily, so
		// there is no name or issuer to check.
		Config: &tls.Config{InsecureSkipVerify: true},
	}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, fmt.Sprint(port)))
	if err != nil {
		return nil, err
	}
	c := &channel{
		conn: conn, onMessage: onMessage, nextID: 1,
		waiting: map[waitKey]chan object{}, connected: map[string]bool{}, closed: make(chan struct{}),
	}
	go c.read()
	go c.heartbeat()
	return c, c.connect(platformID)
}

func (c *channel) send(namespace, destination string, payload object) error {
	text, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = c.conn.Write(message{senderID, destination, namespace, string(text)}.encode())
	return err
}

// connect opens the virtual connection to destination, once.
func (c *channel) connect(destination string) error {
	c.mu.Lock()
	done := c.connected[destination]
	c.connected[destination] = true
	c.mu.Unlock()
	if done {
		return nil
	}
	return c.send(nsConnection, destination, object{
		"type": "CONNECT", "origin": object{}, "userAgent": "TrickCast", "connType": 0,
		"senderInfo": object{"sdkType": 2, "version": "15.0", "browserVersion": "15.0", "platform": 5, "connectionType": 1},
	})
}

// request sends payload under a new number in field and waits for its answer.
func (c *channel) request(ctx context.Context, namespace, destination, field string, payload object, timeout time.Duration) (object, error) {
	answer := make(chan object, 1)
	c.mu.Lock()
	key := waitKey{field, c.nextID}
	c.nextID++
	c.waiting[key] = answer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.waiting, key)
		c.mu.Unlock()
	}()
	payload[field] = key.number
	if err := c.send(namespace, destination, payload); err != nil {
		return nil, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case got := <-answer:
		return got, nil
	case <-timer.C:
		return nil, fmt.Errorf("the TV did not answer %v", payload["type"])
	case <-c.closed:
		return nil, errChannelClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *channel) read() {
	defer c.close()
	head := make([]byte, 4)
	for {
		_ = c.conn.SetReadDeadline(time.Now().Add(silenceLimit))
		if _, err := io.ReadFull(c.conn, head); err != nil {
			return
		}
		size := binary.BigEndian.Uint32(head)
		if size > maxMessage {
			return
		}
		body := make([]byte, size)
		if _, err := io.ReadFull(c.conn, body); err != nil {
			return
		}
		m, err := decodeMessage(body)
		if err != nil {
			return
		}
		var payload object
		if json.Unmarshal([]byte(m.payload), &payload) != nil || payload == nil {
			continue
		}
		c.dispatch(m, payload)
	}
}

func (c *channel) dispatch(m message, payload object) {
	if m.namespace == nsHeartbeat {
		if payload["type"] == "PING" {
			_ = c.send(nsHeartbeat, m.source, object{"type": "PONG"})
		}
		return
	}
	for _, field := range []string{"requestId", "seqNum"} {
		number := whole(payload[field])
		if number == 0 {
			continue
		}
		c.mu.Lock()
		answer := c.waiting[waitKey{field, number}]
		c.mu.Unlock()
		if answer != nil {
			select {
			case answer <- payload:
			default:
			}
			break
		}
	}
	if c.onMessage != nil {
		c.onMessage(m.namespace, m.source, payload)
	}
}

func (c *channel) heartbeat() {
	ticker := time.NewTicker(pingEvery)
	defer ticker.Stop()
	for {
		if c.send(nsHeartbeat, platformID, object{"type": "PING"}) != nil {
			c.close()
			return
		}
		select {
		case <-ticker.C:
		case <-c.closed:
			return
		}
	}
}

func (c *channel) close() {
	c.closeOnce.Do(func() {
		close(c.closed)
		_ = c.conn.Close()
	})
}

// app is a receiver application as RECEIVER_STATUS describes it.
type app struct{ id, session, transport string }

func findApp(status object, appID string) *app {
	inner, _ := status["status"].(map[string]any)
	apps, _ := inner["applications"].([]any)
	for _, item := range apps {
		entry, _ := item.(map[string]any)
		if entry["appId"] == appID {
			session, _ := entry["sessionId"].(string)
			transport, _ := entry["transportId"].(string)
			if transport != "" {
				return &app{appID, session, transport}
			}
		}
	}
	return nil
}

// launch starts appID on the receiver and connects to it.
func (c *channel) launch(ctx context.Context, appID string) (*app, error) {
	status, err := c.request(ctx, nsReceiver, platformID, "requestId", object{"type": "LAUNCH", "appId": appID}, 20*time.Second)
	if err != nil {
		return nil, err
	}
	for attempt := 0; ; attempt++ {
		if status["type"] == "LAUNCH_ERROR" {
			return nil, fmt.Errorf("the TV refused to start casting (%v)", status["reason"])
		}
		if found := findApp(status, appID); found != nil {
			return found, c.connect(found.transport)
		}
		if attempt == 6 {
			return nil, errors.New("the TV did not start casting")
		}
		// Some TVs answer with the status from before and start the app a moment later.
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		status, err = c.request(ctx, nsReceiver, platformID, "requestId", object{"type": "GET_STATUS"}, 5*time.Second)
		if err != nil {
			return nil, err
		}
	}
}

func (c *channel) stopApp(a *app) {
	if a == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = c.request(ctx, nsReceiver, platformID, "requestId", object{"type": "STOP", "sessionId": a.session}, 2*time.Second)
}

func (c *channel) setVolume(level float64) error {
	return c.send(nsReceiver, platformID, object{"type": "SET_VOLUME", "requestId": 0, "volume": object{"level": level}})
}

func whole(v any) int {
	n, _ := v.(float64)
	return int(n)
}
