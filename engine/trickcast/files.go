package trickcast

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"
)

// fileServer gives the TV the one file being played, at an address no one else
// on the network can guess.
type fileServer struct {
	file     *os.File
	path     string
	port     int
	listener net.Listener
	http     *http.Server
}

func serveFile(file *os.File, size int64, contentType string) (*fileServer, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	if info, err := file.Stat(); err == nil && info.Mode().IsRegular() {
		size = info.Size()
	}
	if size <= 0 {
		return nil, fmt.Errorf("this file cannot be read directly; save it to the phone first")
	}
	listener, err := net.Listen("tcp", ":0")
	if err != nil {
		return nil, err
	}
	s := &fileServer{file: file, path: "/" + hex.EncodeToString(raw), port: listener.Addr().(*net.TCPAddr).Port, listener: listener}
	s.http = &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != s.path {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Accept-Encoding, Range")
		w.Header().Set("Access-Control-Expose-Headers", "Content-Length, Content-Range, Accept-Ranges")
		if r.Method == http.MethodOptions {
			return
		}
		w.Header().Set("Content-Type", contentType)
		// A reader of its own per request: the TV opens several at once.
		http.ServeContent(w, r, "", time.Time{}, io.NewSectionReader(s.file, 0, size))
	})}
	go func() { _ = s.http.Serve(listener) }()
	return s, nil
}

func (s *fileServer) url(ip string) string {
	return "http://" + net.JoinHostPort(ip, fmt.Sprint(s.port)) + s.path
}

func (s *fileServer) close() {
	_ = s.http.Close()
	_ = s.file.Close()
}
