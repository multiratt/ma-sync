package logging

import (
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync/atomic"
)

var verbose atomic.Bool

var (
	reBearerJWT = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9\-._~+/]+=*`)
	reJSONTok   = regexp.MustCompile(`(?i)("(?:token|password|access_token|pairing_psk)"\s*:\s*")[^"]+(")`)
	reJWT       = regexp.MustCompile(`eyJ[A-Za-z0-9\-_]{10,}\.[A-Za-z0-9\-_]{10,}\.[A-Za-z0-9\-_]*`)
)

// SetVerbose enables or disables DEBUG log output.
func SetVerbose(v bool) {
	verbose.Store(v)
}

// IsVerbose reports whether DEBUG log output is enabled.
func IsVerbose() bool {
	return verbose.Load()
}

// Redact masks bearer tokens, JWTs, and password/token JSON fields from log strings.
func Redact(s string) string {
	if s == "" {
		return s
	}
	s = reBearerJWT.ReplaceAllString(s, "${1}[REDACTED]")
	s = reJSONTok.ReplaceAllString(s, "${1}[REDACTED]${2}")
	s = reJWT.ReplaceAllString(s, "[JWT_REDACTED]")
	return s
}

func emit(level, tag, format string, args ...any) {
	msg := format
	if len(args) > 0 {
		msg = Redact(sprintfSafe(format, args...))
	} else {
		msg = Redact(msg)
	}
	tag = strings.ToUpper(strings.TrimSpace(tag))
	if tag == "" {
		tag = "APP"
	}
	log.Printf("[%s] [%s] %s", level, tag, msg)
}

func sprintfSafe(format string, args ...any) string {
	return fmt.Sprintf(format, args...)
}

func Info(tag, format string, args ...any) {
	emit("INFO", tag, format, args...)
}

func Warn(tag, format string, args ...any) {
	emit("WARN", tag, format, args...)
}

func Error(tag, format string, args ...any) {
	emit("ERROR", tag, format, args...)
}

func Debug(tag, format string, args ...any) {
	if !verbose.Load() {
		return
	}
	emit("DEBUG", tag, format, args...)
}
