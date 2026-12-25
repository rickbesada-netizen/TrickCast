package updater

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestUpdate(t *testing.T) {
	var archive bytes.Buffer
	z := gzip.NewWriter(&archive)
	w := tar.NewWriter(z)
	_ = w.WriteHeader(&tar.Header{Name: "TrickCast", Mode: 0o755, Size: 3, Typeflag: tar.TypeReg})
	_, _ = w.Write([]byte("new"))
	w.Close()
	z.Close()
	sum := sha256.Sum256(archive.Bytes())
	release := Release{Build: 8, Version: "1.0.8", File: "TrickCast-Linux.tar.gz", Size: int64(archive.Len()), SHA256: hex.EncodeToString(sum[:])}
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/update-test.json":
			_ = json.NewEncoder(rw).Encode(release)
		case "/" + release.File:
			_, _ = rw.Write(archive.Bytes())
		default:
			http.NotFound(rw, r)
		}
	}))
	defer server.Close()
	installed := filepath.Join(t.TempDir(), "TrickCast")
	if err := os.WriteFile(installed, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	now := func() string { text, _ := os.ReadFile(installed); return string(text) }

	if r, err := (Updater{server.URL + "/", "test", 8}).Check(t.Context()); r != nil || err != nil {
		t.Fatal("the newest has an update", r, err)
	}
	if _, err := (Updater{server.URL + "/", "none", 8}).Check(t.Context()); err == nil {
		t.Fatal("no answer passes for being up to date")
	}
	u := Updater{server.URL + "/", "test", 7}
	r, err := u.Check(t.Context())
	if err != nil || r == nil {
		t.Fatal(r, err)
	}
	broken := *r
	broken.SHA256 = "00"
	if err := u.Install(t.Context(), &broken, installed, func(float64) {}); err == nil || now() != "old" {
		t.Fatal("a broken download was installed", err)
	}
	done := 0.0
	if err := u.Install(t.Context(), r, installed, func(p float64) { done = p }); err != nil || now() != "new" || done != 1 {
		t.Fatal(err, now(), done)
	}
	if info, _ := os.Stat(installed); info.Mode()&0o100 == 0 {
		t.Fatal("the new program cannot be run")
	}
	Clean(installed)
	if left, _ := os.ReadDir(filepath.Dir(installed)); len(left) != 1 {
		t.Fatal("something was left behind", left)
	}
	release.File = "../evil"
	if r, err := u.Check(t.Context()); err == nil {
		t.Fatal("a path was taken for a file name", r)
	}
	if got := Installed("/A/TrickCast.app/Contents/MacOS/TrickCast"); got != "/A/TrickCast.app" {
		t.Fatal(got)
	}
}
