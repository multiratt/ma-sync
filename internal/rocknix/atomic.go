package rocknix

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func CopyFileAtomic(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	_ = out.Sync()
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func WriteFileAtomic(dst string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if f, err := os.Open(tmp); err == nil {
		_ = f.Sync()
		_ = f.Close()
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// BackupFile copies filePath into backupDir with a UTC timestamp prefix and prunes older backups.
func BackupFile(filePath, backupDir string, keepCount int) (string, error) {
	if _, err := os.Stat(filePath); err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return "", err
	}
	base := filepath.Base(filePath)
	ts := time.Now().UTC().Format("20060102T150405.000000000Z")
	dst := filepath.Join(backupDir, fmt.Sprintf("%s_%s", ts, base))
	if err := CopyFileAtomic(filePath, dst); err != nil {
		return "", fmt.Errorf("backup %s: %w", filePath, err)
	}
	if keepCount > 0 {
		_ = pruneBackups(backupDir, base, keepCount)
	}
	return dst, nil
}

func pruneBackups(backupDir, base string, keepCount int) error {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return err
	}
	suffix := "_" + base
	var matches []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), suffix) {
			matches = append(matches, e.Name())
		}
	}
	if len(matches) <= keepCount {
		return nil
	}
	sort.Strings(matches)
	for _, name := range matches[:len(matches)-keepCount] {
		_ = os.Remove(filepath.Join(backupDir, name))
	}
	return nil
}
