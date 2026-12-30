package updater

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestNotice(t *testing.T) {
	code, says := 200, `{"state":"live","message":"","link":""}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(says))
	}))
	file := filepath.Join(t.TempDir(), "status.json")
	if KeptNotice(file).Ended() {
		t.Fatal("ended before anyone said so")
	}
	if n, err := AskNotice(t.Context(), server.URL, file); err != nil || n.Ended() {
		t.Fatal(n, err)
	}
	says = `{"state":"ended","message":"Bye","link":"javascript:x"}`
	if n, err := AskNotice(t.Context(), server.URL, file); err != nil || !n.Ended() || n.Link != "" {
		t.Fatal(n, err)
	}
	for _, broken := range []string{"", "{}", "<html>"} {
		says = broken
		if _, err := AskNotice(t.Context(), server.URL, file); err == nil {
			t.Fatalf("%q was taken for an answer", broken)
		}
	}
	server.Close()
	if _, err := AskNotice(t.Context(), server.URL, file); err == nil || !KeptNotice(file).Ended() {
		t.Fatal("being offline brought it back")
	}
}
