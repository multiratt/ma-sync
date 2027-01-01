package websetup

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ma-rocknix/internal/config"
	"ma-rocknix/internal/ma"
	"ma-rocknix/internal/store"
)

func TestWebSetupAndCompanion(t *testing.T) {
	maSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/info":
			_ = json.NewEncoder(w).Encode(ma.ServerInfo{ServerVersion: "2.8.0", ServerName: "My MA"})
		case "/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "token": "tok-123", "user": map[string]any{"display_name": "Alice"}})
		}
	}))
	defer maSrv.Close()

	cfg := config.Default(t.TempDir())
	played := make(chan string, 1)
	saved := make(chan SavedResult, 1)

	srv, err := startWithAddr(cfg, "127.0.0.1:0", nil, func(res SavedResult) {
		saved <- res
	}, CompanionHooks{
		Search: func(_ context.Context, q string) ([]store.Track, error) {
			return []store.Track{{URI: "t:1", Name: "เพลง: " + q, Artist: "TH"}}, nil
		},
		PlayTrack: func(tr store.Track) { played <- tr.URI },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()

	base := "http://" + srv.listener.Addr().String()
	// Token required
	resp, err := http.Get(base + "/")
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without token, got %v %v", resp, err)
	}

	// Test index with token
	resp, err = http.Get(base + "/?t=" + srv.Token())
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 index, got %v %v", resp, err)
	}

	// Test companion Thai search
	body, _ := json.Marshal(map[string]string{"query": "รัก"})
	resp, err = http.Post(base+"/api/search?t="+srv.Token(), "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var sr struct {
		OK     bool          `json:"ok"`
		Tracks []store.Track `json:"tracks"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&sr)
	if !sr.OK || len(sr.Tracks) != 1 || !strings.Contains(sr.Tracks[0].Name, "รัก") {
		t.Fatalf("companion search failed: %+v", sr)
	}

	// Save & login
	saveBody, _ := json.Marshal(map[string]any{
		"server_url": maSrv.URL, "auth_method": "password", "username": "alice", "password": "pw", "stream_quality": "flac",
	})
	resp, err = http.Post(base+"/api/save?t="+srv.Token(), "application/json", bytes.NewReader(saveBody))
	if err != nil {
		t.Fatal(err)
	}
	res := <-saved
	if res.Token != "tok-123" || res.StreamQuality != "flac" {
		t.Fatalf("unexpected saved result: %+v", res)
	}
}
