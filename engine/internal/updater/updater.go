// Package updater finds out whether a newer TrickCast has been published and
// puts it in place of the running one. Each published file comes with a small
// description, update-PLATFORM.json, made by tools/describe_update.py.
package updater

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Published is where the builds are.
const Published = "https://github.com/rickbesada-netizen/TrickCast/releases/download/latest/"

type Release struct {
	Build   int    `json:"build"`
	Version string `json:"version"`
	File    string `json:"file"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
}

type Updater struct {
	Base     string // Published, or a test's
	Platform string // windows, mac, linux-amd64 or linux-arm64
	Build    int    // of the running program
}

// Check returns the newer release, or nil if this is the newest.
func (u Updater) Check(ctx context.Context) (*Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	body, err := u.get(ctx, "update-"+u.Platform+".json")
	if err != nil {
		return nil, err
	}
	defer body.Close()
	var r Release
	if err := json.NewDecoder(io.LimitReader(body, 1<<16)).Decode(&r); err != nil {
		return nil, err
	}
	if r.Build <= u.Build {
		return nil, nil
	}
	if r.File == "" || r.File != filepath.Base(r.File) || strings.ContainsAny(r.File, `/\`) || r.Size <= 0 || r.Size > 1<<30 {
		return nil, errors.New("the update's description makes no sense")
	}
	return &r, nil
}

func (u Updater) get(ctx context.Context, name string) (io.ReadCloser, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, u.Base+name, nil)
	if err != nil {
		return nil, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("the download page answered %s", response.Status)
	}
	return response.Body, nil
}

// Installed is what an update replaces: the program, or on a Mac the whole app around it.
func Installed(program string) string {
	if at := strings.LastIndex(program, ".app/Contents/MacOS/"); at >= 0 {
		return program[:at+len(".app")]
	}
	return program
}

// Install downloads r and puts it in installed's place, leaving the old one
// beside it for Clean, since a running program cannot be deleted on Windows.
func (u Updater) Install(ctx context.Context, r *Release, installed string, progress func(float64)) error {
	folder := filepath.Dir(installed)
	work, err := os.MkdirTemp(folder, ".trickcast-update-")
	if err != nil {
		return errors.New("TrickCast is in a folder it may not change. Move it to another folder, such as Documents, and try again.")
	}
	defer os.RemoveAll(work)
	archive := filepath.Join(work, r.File)
	if err := u.download(ctx, r, archive, progress); err != nil {
		return err
	}
	fresh := archive
	switch {
	case strings.HasSuffix(r.File, ".tar.gz"):
		fresh = filepath.Join(work, "fresh")
		err = unpackOnly(archive, fresh)
	case strings.HasSuffix(r.File, ".zip"): // a Mac app, which only ditto unpacks faithfully
		if err = exec.CommandContext(ctx, "ditto", "-x", "-k", archive, filepath.Join(work, "out")).Run(); err == nil {
			fresh = filepath.Join(work, "out", "TrickCast.app")
			_, err = os.Stat(filepath.Join(fresh, "Contents", "MacOS", "TrickCast"))
		}
	}
	if err != nil {
		return fmt.Errorf("The update could not be unpacked: %w", err)
	}
	old := installed + ".old"
	if err := os.RemoveAll(old); err != nil {
		return err
	}
	if err := os.Rename(installed, old); err != nil {
		return err
	}
	if err := os.Rename(fresh, installed); err != nil {
		_ = os.Rename(old, installed)
		return err
	}
	return nil
}

func (u Updater) download(ctx context.Context, r *Release, to string, progress func(float64)) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	body, err := u.get(ctx, r.File)
	if err != nil {
		return fmt.Errorf("The update could not be downloaded: %w", err)
	}
	defer body.Close()
	file, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	sum := sha256.New()
	counted := &counter{total: r.Size, tell: progress}
	_, err = io.Copy(io.MultiWriter(file, sum, counted), io.LimitReader(body, r.Size+1))
	if closed := file.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return fmt.Errorf("The update could not be downloaded: %w", err)
	}
	if hex.EncodeToString(sum.Sum(nil)) != r.SHA256 {
		return errors.New("The download was not complete. Try again in a few minutes.")
	}
	return nil
}

type counter struct {
	total, done int64
	shown       int64
	tell        func(float64)
}

func (c *counter) Write(p []byte) (int, error) {
	c.done += int64(len(p))
	if percent := c.done * 100 / c.total; percent != c.shown {
		c.shown = percent
		c.tell(min(1, float64(c.done)/float64(c.total)))
	}
	return len(p), nil
}

// unpackOnly takes the one program out of a Linux download.
func unpackOnly(archive, to string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	unzipped, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	entry := tar.NewReader(unzipped)
	head, err := entry.Next()
	if err != nil {
		return err
	}
	if head.Typeflag != tar.TypeReg || filepath.Base(head.Name) != "TrickCast" {
		return errors.New("it does not hold TrickCast")
	}
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, entry)
	if closed := out.Close(); err == nil {
		err = closed
	}
	return err
}

// Clean removes what the last update left, once the old program has ended.
func Clean(installed string) {
	for range 20 {
		if os.RemoveAll(installed+".old") == nil {
			return
		}
		time.Sleep(time.Second)
	}
}
