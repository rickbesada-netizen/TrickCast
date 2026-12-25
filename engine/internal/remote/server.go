package remote

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed page.html
var page []byte

//go:embed join.html
var joinPage string

//go:embed icon.png
var icon []byte

const policy = "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; form-action 'self'"

// Handler serves the remote. Whoever mounts it decides who may reach it.
// Extra commands the hub does not know, such as closing the window, are not its business.
func (h *Hub) Handler() http.Handler { return h.handler(true) }

func (h *Hub) handler(own bool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", policy)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(page)
	})
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		changed, leave := h.watch()
		defer leave()
		flush := http.NewResponseController(w)
		for {
			s := h.snapshot()
			if !own { // a guest uses the remote but does not manage who else may
				s.CanShare, s.Share = false, nil
			}
			text, _ := json.Marshal(s)
			_ = flush.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := fmt.Fprintf(w, "data: %s\n\n", text); err != nil || flush.Flush() != nil {
				return
			}
			select {
			case <-changed:
			case <-time.After(2 * time.Second):
			case <-r.Context().Done():
				return
			case <-h.ctx.Done():
				return
			}
		}
	})
	mux.HandleFunc("POST /do", func(w http.ResponseWriter, r *http.Request) {
		var c Command
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&c); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if c.Do == "share" && !own {
			http.Error(w, "Only the device that shares can change that.", http.StatusForbidden)
			return
		}
		answer(w, h.Do(c))
	})
	mux.HandleFunc("POST /voice", func(w http.ResponseWriter, r *http.Request) {
		l := h.current()
		if l == nil {
			answer(w, errNotConnected)
			return
		}
		v, ok := l.connected().(voiced)
		if !ok {
			answer(w, errors.New("This TV does not take voice from other devices."))
			return
		}
		switch r.URL.Query().Get("do") {
		case "start":
			answer(w, v.voiceStart(r.Context()))
		case "end":
			answer(w, v.voiceEnd())
		default:
			sound, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err == nil {
				err = v.voiceSound(sound)
			}
			answer(w, err)
		}
	})
	mux.HandleFunc("GET /icon.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(icon)
	})
	return mux
}

func answer(w http.ResponseWriter, err error) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Serve offers the remote to this device only, at the address it returns.
func (h *Hub) Serve() (address string, err error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	host, token := listener.Addr().String(), randomText()
	inner := h.Handler()
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The token keeps other apps out; the host check stops DNS tricks. The page itself holds nothing.
		if r.Host != host || r.URL.Path != "/" && !same(r.URL.Query().Get("t"), token) {
			http.Error(w, "not allowed", http.StatusForbidden)
			return
		}
		inner.ServeHTTP(w, r)
	})}
	go func() { _ = server.Serve(listener) }()
	go func() { <-h.ctx.Done(); _ = server.Close() }()
	return "http://" + host + "/#" + token, nil
}

func randomText() string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		panic(err)
	}
	return hex.EncodeToString(raw)
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// Share lets other devices at home, such as an iPhone, use this remote in a browser.
type Share struct {
	Address string `json:"address"`
	Code    string `json:"code"`
}

type sharing struct {
	server *http.Server
	port   int

	mu    sync.Mutex
	code  string
	wrong int
}

const sharePort = 8765

func newCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%06d", n)
}

func (s *sharing) shown() Share {
	s.mu.Lock()
	defer s.mu.Unlock()
	address := "" // not on a home network
	if mine := ownAddresses(); len(mine) > 0 {
		address = "http://" + net.JoinHostPort(mine[0].String(), strconv.Itoa(s.port))
	}
	return Share{Address: address, Code: s.code}
}

// enter checks a code. Ten wrong ones and there is a new code, so guessing gets nowhere.
func (s *sharing) enter(code string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if same(code, s.code) {
		s.wrong = 0
		return true
	}
	if s.wrong++; s.wrong >= 10 {
		s.wrong, s.code = 0, newCode()
	}
	return false
}

func (h *Hub) share(on bool) error {
	h.mu.Lock()
	old := h.sharing
	if on == (old != nil) {
		h.mu.Unlock()
		return nil
	}
	if !on {
		h.sharing = nil
		h.notify()
		h.mu.Unlock()
		_ = old.server.Close()
		return nil
	}
	h.mu.Unlock()

	listener, err := net.Listen("tcp4", ":"+strconv.Itoa(sharePort))
	if err != nil {
		if listener, err = net.Listen("tcp4", ":0"); err != nil {
			return fmt.Errorf("Sharing could not start: %w", err)
		}
	}
	ticket := h.secret("share-ticket") // so a device that joined once stays welcome
	if ticket == "" {
		ticket = randomText()
		h.keepSecret("share-ticket", ticket)
	}
	s := &sharing{port: listener.Addr().(*net.TCPAddr).Port, code: newCode()}
	inner := h.handler(false)
	s.server = &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.Host)
		if net.ParseIP(host) == nil { // a web page pretending to be us
			http.Error(w, "not allowed", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/icon.png" {
			inner.ServeHTTP(w, r)
			return
		}
		cookie, err := r.Cookie("trickcast")
		welcome := err == nil && same(cookie.Value, ticket)
		if r.Method == http.MethodPost && r.URL.Path == "/join" {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
			if s.enter(strings.ReplaceAll(r.FormValue("code"), " ", "")) {
				http.SetCookie(w, &http.Cookie{Name: "trickcast", Value: ticket, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 400 * 24 * 3600})
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			}
			h.change(func(*State) {}) // the code may be new
			time.Sleep(700 * time.Millisecond)
			join(w, "That code is not right. Check it on the device that is sharing.")
			return
		}
		if !welcome {
			if r.URL.Path == "/" {
				join(w, "")
				return
			}
			http.Error(w, "not allowed", http.StatusForbidden)
			return
		}
		// Other sites cannot send this header without permission, which they never get.
		if r.Method == http.MethodPost && r.Header.Get("X-TrickCast") == "" {
			http.Error(w, "not allowed", http.StatusForbidden)
			return
		}
		inner.ServeHTTP(w, r)
	})}
	h.mu.Lock()
	if h.sharing != nil || h.ctx.Err() != nil {
		h.mu.Unlock()
		listener.Close()
		return nil
	}
	h.sharing = s
	h.notify()
	h.mu.Unlock()
	go func() { _ = s.server.Serve(listener) }()
	return nil
}

func join(w http.ResponseWriter, problem string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", policy)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, strings.Replace(joinPage, "<!--problem-->", problem, 1))
}
