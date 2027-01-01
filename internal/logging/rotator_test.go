package logging

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotatingFileWriterRotateReadAndClear(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	w, err := NewRotatingFileWriter(path, 200)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	for i := 0; i < 20; i++ {
		line := fmt.Sprintf("line-%02d: payload-bytes-12345\n", i)
		if _, err := w.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatalf("expected rotated backup file %s.1: %v", path, err)
	}
	total := TotalLogBytes(dir)
	if total <= 0 || total > 500 {
		t.Fatalf("expected bounded total log bytes, got %d", total)
	}

	lines, _, err := ReadTailLines(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) < 6 {
		t.Fatalf("expected at least 6 tail lines across rotated files, got %d", len(lines))
	}
	if !strings.Contains(lines[len(lines)-1], "line-19") {
		t.Fatalf("expected newest line at tail, got %q", lines[len(lines)-1])
	}

	w.SetMaxBytes(80)
	if fi, err := os.Stat(path); err == nil && fi.Size() > 80 {
		t.Fatalf("expected live rotation below 80 bytes, got %d", fi.Size())
	}

	if err := w.Clear(); err != nil {
		t.Fatal(err)
	}
	if TotalLogBytes(dir) != 0 {
		t.Fatalf("expected 0 bytes after Clear, got %d", TotalLogBytes(dir))
	}
}

func TestTaggedLoggerAndRedact(t *testing.T) {
	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(origOut)

	SetVerbose(false)
	Debug("API", "hidden debug line")
	if buf.Len() != 0 {
		t.Fatalf("expected debug suppressed when verbose=false, got %q", buf.String())
	}
	SetVerbose(true)
	Debug("API", "visible debug line")
	Info("PLAY", "Authorization: Bearer super-secret-token-12345")
	Warn("COVER", `{"password":"mypassword","token":"tok123"}`)
	Error("WS", "bad jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcDEF123")
	SetVerbose(false)

	out := buf.String()
	for _, want := range []string{"[DEBUG] [API]", "[INFO] [PLAY]", "[WARN] [COVER]", "[ERROR] [WS]", "[REDACTED]", "[JWT_REDACTED]"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in log output:\n%s", want, out)
		}
	}
	for _, secret := range []string{"super-secret-token-12345", "mypassword", "tok123", "eyJhbGciOiJIUzI1NiJ9"} {
		if strings.Contains(out, secret) {
			t.Errorf("secret %q leaked in log output:\n%s", secret, out)
		}
	}
}
