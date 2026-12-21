package browser

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

//go:embed page.html
var page []byte

const (
	maxViewers   = 6
	maxGuesses   = 8 // wrong codes, from anyone, before new ones wait
	guessWait    = time.Minute
	viewerQueue  = 90
	writeTimeout = 4 * time.Second
)

// Server is the page and its live picture. Viewers type the code the phone shows.
type Server struct {
	Code       string
	Port       int
	onKeyframe func()
	onViewers  func(int)
	http       *http.Server

	mu          sync.Mutex
	tokens      map[string]bool
	wrong       int
	lockedUntil time.Time
	viewers     map[*viewer]bool
	width       int
	height      int
	sps, pps    []byte
	closed      bool
}

type viewer struct {
	frames chan []byte
	conn   net.Conn
	ready  bool // has had the init segment and a keyframe
	seq    uint32
	first  time.Time
	last   uint64
}

// Start serves on port, or on a free one when it is taken.
func Start(port, width, height int, onKeyframe func(), onViewers func(int)) (*Server, error) {
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		if listener, err = net.Listen("tcp", ":0"); err != nil {
			return nil, err
		}
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return nil, err
	}
	s := &Server{
		Code: fmt.Sprintf("%06d", n), Port: listener.Addr().(*net.TCPAddr).Port,
		onKeyframe: onKeyframe, onViewers: onViewers,
		tokens: map[string]bool{}, viewers: map[*viewer]bool{}, width: width, height: height,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(page)
	})
	mux.HandleFunc("POST /code", s.checkCode)
	mux.HandleFunc("GET /live", s.live)
	s.http = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.http.Serve(listener) }()
	return s, nil
}

func (s *Server) checkCode(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 32))
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Now().Before(s.lockedUntil) {
		http.Error(w, "Too many wrong codes. Wait a minute and try again.", http.StatusTooManyRequests)
		return
	}
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(string(body))), []byte(s.Code)) != 1 {
		if s.wrong++; s.wrong >= maxGuesses {
			s.wrong, s.lockedUntil = 0, time.Now().Add(guessWait)
		}
		http.Error(w, "That code is not right. Check the phone.", http.StatusForbidden)
		return
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		http.Error(w, "Try again.", http.StatusInternalServerError)
		return
	}
	token := hex.EncodeToString(raw)
	s.tokens[token], s.wrong = true, 0
	_, _ = io.WriteString(w, token)
}

func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	allowed, full := s.tokens[r.URL.Query().Get("t")], len(s.viewers) >= maxViewers || s.closed
	s.mu.Unlock()
	key := r.Header.Get("Sec-WebSocket-Key")
	hijacker, ok := w.(http.Hijacker)
	switch {
	case !allowed:
		http.Error(w, "code needed", http.StatusForbidden)
		return
	case full:
		http.Error(w, "too many screens", http.StatusServiceUnavailable)
		return
	case key == "" || !ok:
		http.Error(w, "WebSocket only", http.StatusBadRequest)
		return
	}
	conn, stream, err := hijacker.Hijack()
	if err != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	_, err = fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n",
		base64.StdEncoding.EncodeToString(sum[:]))
	if err != nil {
		_ = conn.Close()
		return
	}
	v := &viewer{frames: make(chan []byte, viewerQueue), conn: conn}
	s.mu.Lock()
	s.viewers[v] = true
	count := len(s.viewers)
	s.mu.Unlock()
	s.onViewers(count)
	s.onKeyframe()
	go func() { // anything the browser sends is ignored; a failed read is it leaving
		_, _ = io.Copy(io.Discard, bufio.NewReader(stream))
		s.drop(v)
	}()
	for frame := range v.frames {
		_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		if err := writeFrame(conn, frame); err != nil {
			break
		}
	}
	s.drop(v)
}

// writeFrame sends one WebSocket message; the first byte says text or binary.
func writeFrame(w io.Writer, message []byte) error {
	head := []byte{0x80 | message[0]}
	body := message[1:]
	switch {
	case len(body) < 126:
		head = append(head, byte(len(body)))
	case len(body) < 1<<16:
		head = binary.BigEndian.AppendUint16(append(head, 126), uint16(len(body)))
	default:
		head = binary.BigEndian.AppendUint64(append(head, 127), uint64(len(body)))
	}
	if _, err := w.Write(append(head, body...)); err != nil {
		return err
	}
	return nil
}

func (s *Server) drop(v *viewer) {
	s.mu.Lock()
	present := s.viewers[v]
	delete(s.viewers, v)
	if present {
		close(v.frames)
	}
	count := len(s.viewers)
	s.mu.Unlock()
	_ = v.conn.Close()
	if present {
		s.onViewers(count)
	}
}

// SendVideo passes one Annex B frame, captured at `at`, to every viewer.
func (s *Server) SendVideo(data []byte, key bool, at time.Time) error {
	nals := splitNALs(data)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("stopped")
	}
	for _, nal := range nals {
		if len(nal) < 4 {
			continue
		}
		switch nal[0] & 0x1f {
		case 7:
			s.sps = append([]byte(nil), nal...)
		case 8:
			s.pps = append([]byte(nil), nal...)
		}
	}
	if s.sps == nil || s.pps == nil {
		return nil
	}
	for v := range s.viewers {
		if len(v.frames) > viewerQueue-4 {
			v.ready = false // too slow: skip to the next keyframe
		}
		if !v.ready {
			if !key || len(v.frames) > viewerQueue/2 {
				continue
			}
			v.ready = true
			if v.first.IsZero() {
				v.first = at
			}
			v.frames <- append([]byte{1}, mimeCodec(s.sps)...)
			v.frames <- append([]byte{2}, initSegment(s.sps, s.pps, s.width, s.height)...)
		}
		now := uint64(max(0, at.Sub(v.first).Microseconds()) * timescale / 1_000_000)
		if v.seq > 0 && now <= v.last {
			now = v.last + 1
		}
		v.seq++
		v.last = now
		v.frames <- append([]byte{2}, fragment(v.seq, now, timescale/30, key, nals)...)
	}
	return nil
}

// Stop ends every viewer and the server.
func (s *Server) Stop() {
	s.mu.Lock()
	s.closed = true
	viewers := make([]*viewer, 0, len(s.viewers))
	for v := range s.viewers {
		viewers = append(viewers, v)
	}
	s.mu.Unlock()
	for _, v := range viewers {
		s.drop(v)
	}
	_ = s.http.Close()
}
