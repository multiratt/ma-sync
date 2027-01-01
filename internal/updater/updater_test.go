package updater

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestCompareVersionsAndAssets(t *testing.T) {
	if CompareVersions("0.6.0", "0.5.0") != 1 {
		t.Fatal("expected 0.6.0 > 0.5.0")
	}
	if CompareVersions("v0.6.0", "0.6.0") != 0 {
		t.Fatal("expected v0.6.0 == 0.6.0")
	}
	if CompareVersions("0.5.9", "0.6.0") != -1 {
		t.Fatal("expected 0.5.9 < 0.6.0")
	}
	cases := map[string]string{
		"rocknix":  ROCKNIXAssetName,
		"knulli":   KnulliAssetName,
		"batocera": KnulliAssetName,
		"arkos":    ArkOSAssetName,
		"muos":     MuOSAssetName,
		"nextui":   NextUIAssetName,
		"anbernic": AnbernicAssetName,
		"onion":    OnionAssetName,
		"minui":    OnionAssetName,
	}
	for k, want := range cases {
		if got := AssetNameForTarget(k); got != want {
			t.Errorf("AssetNameForTarget(%q) = %q, want %q", k, got, want)
		}
	}
}

func TestCheckLatestDownloadAndApplyZip(t *testing.T) {
	// Build a minimal fake ARM64 ELF inside a zip matching ROCKNIX layout.
	tmp := t.TempDir()
	zipPath := filepath.Join(tmp, "rel.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	fw, err := zw.Create("MA-Sync/ma-rocknix")
	if err != nil {
		t.Fatal(err)
	}
	fakeELF := make([]byte, 64)
	fakeELF[0], fakeELF[1], fakeELF[2], fakeELF[3] = 0x7f, 'E', 'L', 'F'
	fakeELF[4], fakeELF[5], fakeELF[18], fakeELF[19] = 2, 1, 0xB7, 0x00
	if _, err := fw.Write(fakeELF); err != nil {
		t.Fatal(err)
	}
	_ = zw.Close()
	_ = zf.Close()

	zipBytes, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(zipBytes)
	digest := "sha256:" + hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/dl/pkg.zip" {
			_, _ = w.Write(zipBytes)
			return
		}
		_ = json.NewEncoder(w).Encode(githubRelease{
			TagName: "v0.7.0",
			HTMLURL: "https://github.com/example/ma-sync/releases/tag/v0.7.0",
			Body:    "## Highlights\n- **Faster seek** for Sendspin\n- Multi-CFW support\n",
			Assets: []githubAsset{{
				Name:               ROCKNIXAssetName,
				BrowserDownloadURL: srv.URL + "/dl/pkg.zip",
				Size:               int64(len(zipBytes)),
				Digest:             digest,
			}},
		})
	}))
	defer srv.Close()

	oldBase := APIBaseURL
	APIBaseURL = srv.URL
	defer func() { APIBaseURL = oldBase }()

	info, err := CheckLatest(context.Background(), "example/ma-sync", "0.6.0", "rocknix", "")
	if err != nil {
		t.Fatalf("CheckLatest: %v", err)
	}
	if !info.HasUpdate || info.LatestVersion != "0.7.0" || len(info.ShortNotes) != 2 {
		t.Fatalf("unexpected ReleaseInfo: %+v", info)
	}

	dlPath := filepath.Join(tmp, "downloaded.zip")
	if err := DownloadAsset(context.Background(), info, dlPath, nil); err != nil {
		t.Fatalf("DownloadAsset: %v", err)
	}

	appDir := filepath.Join(tmp, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(appDir, "ma-rocknix"), []byte("old"), 0o755)
	_ = os.WriteFile(filepath.Join(appDir, "config.json"), []byte(`{"keep":true}`), 0o644)

	installed, err := ApplyZipUpdate(dlPath, appDir)
	if err != nil {
		t.Fatalf("ApplyZipUpdate: %v", err)
	}
	if installed != filepath.Join(appDir, "ma-rocknix") {
		t.Fatalf("unexpected installed path: %s", installed)
	}
	gotCfg, _ := os.ReadFile(filepath.Join(appDir, "config.json"))
	if string(gotCfg) != `{"keep":true}` {
		t.Fatalf("config.json was modified: %s", string(gotCfg))
	}
}
