package logging

import (
	"bufio"
	"os"
	"path/filepath"
	"sync"
)

const DefaultMaxBytes int64 = 512 * 1024

// RotatingFileWriter writes log output to a single file and rotates to "<path>.1"
// once it reaches maxBytes (total disk footprint capped at ~2x maxBytes).
type RotatingFileWriter struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	curSize  int64
	file     *os.File
}

func NewRotatingFileWriter(path string, maxBytes int64) (*RotatingFileWriter, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	var sz int64
	if fi, err := f.Stat(); err == nil {
		sz = fi.Size()
	}
	return &RotatingFileWriter{
		path:     path,
		maxBytes: maxBytes,
		curSize:  sz,
		file:     f,
	}, nil
}

func (w *RotatingFileWriter) Path() string {
	return w.path
}

func (w *RotatingFileWriter) SetMaxBytes(maxBytes int64) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.maxBytes = maxBytes
	if w.curSize > w.maxBytes && w.file != nil {
		_ = w.rotateLocked()
	}
}

func (w *RotatingFileWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return 0, err
		}
		w.file = f
		if fi, err := f.Stat(); err == nil {
			w.curSize = fi.Size()
		}
	}
	if w.curSize > 0 && w.curSize+int64(len(p)) > w.maxBytes {
		_ = w.rotateLocked()
	}
	n, err := w.file.Write(p)
	w.curSize += int64(n)
	return n, err
}

func (w *RotatingFileWriter) rotateLocked() error {
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	backup := w.path + ".1"
	_ = os.Remove(backup)
	_ = os.Rename(w.path, backup)
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	w.file = f
	w.curSize = 0
	return nil
}

func (w *RotatingFileWriter) Clear() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = os.Remove(w.path + ".1")
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	w.file = f
	w.curSize = 0
	return nil
}

func (w *RotatingFileWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

func TotalLogBytes(logsDir string) int64 {
	var total int64
	for _, name := range []string{"app.log", "app.log.1"} {
		if fi, err := os.Stat(filepath.Join(logsDir, name)); err == nil {
			total += fi.Size()
		}
	}
	return total
}

func ClearLogs(logsDir string) error {
	_ = os.Remove(filepath.Join(logsDir, "app.log.1"))
	p := filepath.Join(logsDir, "app.log")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	return f.Close()
}

// ReadTailLines reads up to maxLines trailing lines from path (prepending tail of path+".1" if needed).
func ReadTailLines(path string, maxLines int) ([]string, int64, error) {
	if maxLines <= 0 {
		maxLines = 400
	}
	var totalSize int64
	curLines, curSize, err := readFileLines(path, maxLines)
	if err != nil && !os.IsNotExist(err) {
		return nil, 0, err
	}
	totalSize += curSize

	if len(curLines) < maxLines {
		bakPath := path + ".1"
		bakLines, bakSize, bakErr := readFileLines(bakPath, maxLines-len(curLines))
		if bakErr == nil {
			totalSize += bakSize
			curLines = append(bakLines, curLines...)
		}
	} else {
		if fi, sErr := os.Stat(path + ".1"); sErr == nil {
			totalSize += fi.Size()
		}
	}
	if len(curLines) > maxLines {
		curLines = curLines[len(curLines)-maxLines:]
	}
	return curLines, totalSize, nil
}

func readFileLines(path string, maxLines int) ([]string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	var sz int64
	if fi, err := f.Stat(); err == nil {
		sz = fi.Size()
	}
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return lines, sz, nil
}
