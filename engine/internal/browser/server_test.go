package browser

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func post(t *testing.T, s *Server, code string) (int, string) {
	r, err := http.Post(fmt.Sprintf("http://127.0.0.1:%d/code", s.Port), "text/plain", strings.NewReader(code))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	body, _ := io.ReadAll(r.Body)
	return r.StatusCode, string(body)
}

func TestCodeGuardsThePicture(t *testing.T) {
	s, err := Start(0, 1280, 720, func() {}, func(int) {})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	r, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/live?t=", s.Port))
	if err != nil || r.StatusCode != http.StatusForbidden {
		t.Fatalf("the picture was open to anyone: %v %v", r, err)
	}
	r.Body.Close()
	if status, token := post(t, s, s.Code); status != 200 || len(token) != 32 {
		t.Fatalf("right code refused: %d %q", status, token)
	}
	for range maxGuesses {
		if status, _ := post(t, s, "wrong"); status != http.StatusForbidden {
			t.Fatalf("wrong code: %d", status)
		}
	}
	if status, _ := post(t, s, s.Code); status != http.StatusTooManyRequests {
		t.Fatalf("guessing was not slowed: %d", status)
	}
}

func TestSplitNALs(t *testing.T) {
	got := splitNALs([]byte{0, 0, 0, 1, 0x67, 1, 0, 0, 1, 0x68, 2, 0, 0, 0, 1, 0x65, 3, 4})
	if len(got) != 3 || got[0][0] != 0x67 || got[1][0] != 0x68 || len(got[1]) != 2 || len(got[2]) != 3 {
		t.Fatalf("%v", got)
	}
}
