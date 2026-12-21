package trickcast

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestServeFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.mp4")
	if err := os.WriteFile(path, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, _ := os.Open(path)
	s, err := serveFile(file, 0, "video/mp4")
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	request, _ := http.NewRequest("GET", s.url("127.0.0.1"), nil)
	request.Header.Set("Range", "bytes=2-4")
	r, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != http.StatusPartialContent || string(body) != "234" || r.Header.Get("Content-Type") != "video/mp4" {
		t.Fatalf("%d %q %v", r.StatusCode, body, r.Header)
	}
	r, err = http.Get("http://127.0.0.1:" + s.url("x")[len("http://x:"):][:len(s.url("x"))-len("http://x:")-33] + "/other")
	if err != nil || r.StatusCode != http.StatusNotFound {
		t.Fatalf("another path answered: %v %v", r, err)
	}
	r.Body.Close()
}
