//go:build smoke

package smoke

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestCatalogLivePushesWhenTheEngineMoves (v0.37.0, venture-overview hub QUESTIONS CZ item 4): the catalog's live
// route sends the catalog at once, then again when a command's event is applied, with no one reading it again.
func TestCatalogLivePushesWhenTheEngineMoves(t *testing.T) {
	h := startBackend(t, nil) // --tutorial: the task domain and its projection
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, h.BackendURL+"/api/cqrs/catalog/live", nil)
	req.Header.Set("Authorization", h.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("catalog live: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	pushes := make(chan int64, 8)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var cat struct {
				Totals struct {
					MaxPosition int64 `json:"maxPosition"`
				} `json:"totals"`
			}
			if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &cat) == nil {
				pushes <- cat.Totals.MaxPosition
			}
		}
		close(pushes)
	}()
	next := func(what string) int64 {
		select {
		case p, ok := <-pushes:
			if !ok {
				t.Fatalf("%s: the stream ended", what)
			}
			return p
		case <-time.After(15 * time.Second):
			t.Fatalf("%s: nothing pushed", what)
		}
		return 0
	}
	first := next("the first catalog")
	h.command("task", "live-1", "CreateTask", map[string]string{"title": "pushed"})
	for {
		if p := next("after a command"); p > first {
			return // the append, applied, was pushed
		}
	}
}
