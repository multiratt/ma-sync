package websetup

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

func TestSDCardManagerAPIUploadMkdirRenameDeleteAndPathTraversal(t *testing.T) {
	dir := t.TempDir()
	musicDir := filepath.Join(dir, "music")
	cfg := config.Default(dir)
	cfg.MusicDir = musicDir
	rescans := 0

	srv, err := startWithAddr(cfg, "127.0.0.1:0", nil, nil, CompanionHooks{
		SDMusicDir: musicDir,
		OnSDChanged: func() (int, error) {
			rescans++
			return rescans, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()

	base := "http://" + srv.listener.Addr().String()
	tok := srv.Token()

	// Auth required
	if resp, err := http.Get(base + "/sd"); err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on /sd without token, got %v %v", resp, err)
	}
	if resp, err := http.Get(base + "/sd?t=" + tok); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /sd with token, got %v %v", resp, err)
	}

	// Path traversal rejected
	if resp, err := http.Get(base + "/api/sd/list?t=" + tok + "&path=../../etc"); err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal list, got %v %v", resp, err)
	}

	// Mkdir
	mkBody, _ := json.Marshal(map[string]string{"path": "", "name": "Rock"})
	if resp, err := http.Post(base+"/api/sd/mkdir?t="+tok, "application/json", bytes.NewReader(mkBody)); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("mkdir failed: %v %v", resp, err)
	}

	// Multipart upload into Rock/
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("files", "sample.mp3")
	_, _ = io.WriteString(fw, "fakemp3bytes")
	fwBad, _ := mw.CreateFormFile("files", "malware.exe")
	_, _ = io.WriteString(fwBad, "nope")
	_ = mw.Close()

	req, _ := http.NewRequest(http.MethodPost, base+"/api/sd/upload?t="+tok+"&path=Rock", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("upload failed: %v %v", resp, err)
	}
	if _, err := os.Stat(filepath.Join(musicDir, "Rock", "sample.mp3")); err != nil {
		t.Fatalf("expected uploaded sample.mp3 on disk: %v", err)
	}
	if _, err := os.Stat(filepath.Join(musicDir, "Rock", "malware.exe")); !os.IsNotExist(err) {
		t.Fatal("unsupported .exe must be rejected")
	}

	// Rename
	rnBody, _ := json.Marshal(map[string]string{"path": "Rock/sample.mp3", "new_name": "renamed.mp3"})
	if resp, err := http.Post(base+"/api/sd/rename?t="+tok, "application/json", bytes.NewReader(rnBody)); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("rename failed: %v %v", resp, err)
	}
	if _, err := os.Stat(filepath.Join(musicDir, "Rock", "renamed.mp3")); err != nil {
		t.Fatalf("expected renamed.mp3 on disk: %v", err)
	}

	// Delete root rejected
	delRoot, _ := json.Marshal(map[string]string{"path": ""})
	if resp, err := http.Post(base+"/api/sd/delete?t="+tok, "application/json", bytes.NewReader(delRoot)); err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 deleting root, got %v %v", resp, err)
	}

	// Delete file
	delBody, _ := json.Marshal(map[string]string{"path": "Rock/renamed.mp3"})
	if resp, err := http.Post(base+"/api/sd/delete?t="+tok, "application/json", bytes.NewReader(delBody)); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("delete failed: %v %v", resp, err)
	}
	if _, err := os.Stat(filepath.Join(musicDir, "Rock", "renamed.mp3")); !os.IsNotExist(err) {
		t.Fatal("expected deleted file removed")
	}
	if rescans < 3 {
		t.Fatalf("expected rescan triggered on upload/rename/delete, got %d", rescans)
	}
}
