package updater

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

// StatusPage says whether TrickCast is still offered; its owner decides that on the website.
const StatusPage = "https://trickcast.netlify.app/api/status"

// Notice is the website's answer. Only the state "ended" stops the app.
type Notice struct {
	State   string `json:"state"`
	Message string `json:"message"`
	Link    string `json:"link"`
}

func (n Notice) Ended() bool { return n.State == "ended" }

// AskNotice asks page and keeps the answer in file for when there is no
// connection. Without an answer nothing changes.
func AskNotice(ctx context.Context, page, file string) (Notice, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var n Notice
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, page, nil)
	if err != nil {
		return n, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return n, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return n, fmt.Errorf("the status page answered %s", response.Status)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<16)).Decode(&n); err != nil {
		return n, err
	}
	switch n.State {
	case "live", "paused", "ended":
	default:
		return n, fmt.Errorf("the status page said %q", n.State)
	}
	if link, err := url.Parse(n.Link); err != nil || link.Scheme != "https" {
		n.Link = ""
	}
	if text, err := json.Marshal(n); err == nil {
		_ = os.WriteFile(file, text, 0o600)
	}
	return n, nil
}

// KeptNotice is the last answer, or an empty one.
func KeptNotice(file string) (n Notice) {
	if text, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(text, &n)
	}
	return n
}
