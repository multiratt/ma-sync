package config

import (
	"testing"
)

func TestConfigRoundTripAndIdentity(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.IsConfigured() {
		t.Fatal("fresh config should not be configured")
	}
	if len(cfg.ClientID) != 43 {
		t.Fatalf("expected 43-char client_id, got %d (%q)", len(cfg.ClientID), cfg.ClientID)
	}
	priv, pub, err := cfg.IdentityKeyBytes()
	if err != nil || len(priv) != 32 || len(pub) != 32 {
		t.Fatalf("invalid identity keys: err=%v priv=%d pub=%d", err, len(priv), len(pub))
	}
	psk, err := cfg.PairingPSKBytes()
	if err != nil || len(psk) != 32 {
		t.Fatalf("invalid pairing PSK: err=%v len=%d", err, len(psk))
	}

	origClientID := cfg.ClientID
	cfg.ServerURL = "https://ma.example.com/"
	cfg.Token = "test-token-123"
	cfg.Username = "alice"
	cfg.StreamQuality = "flac"
	cfg.MaxCacheMB = 2048
	cfg.Volume = 150 // should clamp to 100
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.IsConfigured() {
		t.Fatal("loaded config should be configured")
	}
	if loaded.ServerURL != "https://ma.example.com" {
		t.Fatalf("expected trimmed URL, got %q", loaded.ServerURL)
	}
	if loaded.ClientID != origClientID {
		t.Fatalf("identity should persist: %q != %q", loaded.ClientID, origClientID)
	}
	if loaded.Volume != 100 {
		t.Fatalf("expected volume clamped to 100, got %d", loaded.Volume)
	}
	if loaded.StreamQuality != "flac" || loaded.MaxCacheMB != 2048 {
		t.Fatalf("unexpected settings: quality=%s cache=%d", loaded.StreamQuality, loaded.MaxCacheMB)
	}

	loaded.ClearAuth()
	if loaded.IsConfigured() {
		t.Fatal("config should not be configured after ClearAuth")
	}
}
