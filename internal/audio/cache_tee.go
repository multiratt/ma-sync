package audio

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/tphakala/go-opus/opus"

	"ma-rocknix/internal/logging"
)

const cacheTeeBufSize = 64 * 1024
const cacheTeeChanCap = 256

// CacheTee passively records Sendspin stream chunks for a single track into a .part file
// using a buffered async writer goroutine so exFAT SD card I/O never stalls audio decoding.
// Only if the track plays cleanly to completion (>= 90% of expectedDurS when known) is it
// atomically finalized into cache/tracks/<sha1>.<ext>. It never overwrites a larger file.
type CacheTee struct {
	mu              sync.Mutex
	cacheDir        string
	trackURI        string
	codec           string // "opus" | "flac"
	sampleRate      int
	channels        int
	expectedDurS    int
	flacBlockSize   int
	partPath        string
	finalPath       string
	file            *os.File
	bw              *bufio.Writer
	oggWriter       *OggOpusWriter
	writeCh         chan []byte
	doneCh          chan struct{}
	chClosed        bool
	packets         int
	bytesOut        int64
	capturedSamples uint64 // Opus samples @ 48kHz (or FLAC decoded samples via AddDecodedSamples)
	decodedSamples  uint64 // Exact PCM frames fed from decoder (48kHz)
	poisoned        bool
	finalized       bool
}

func CacheFilePath(cacheDir, trackURI, codec string) string {
	sum := sha1.Sum([]byte(trackURI))
	ext := ".ogg"
	if strings.ToLower(codec) == "flac" {
		ext = ".flac"
	}
	return filepath.Join(cacheDir, hex.EncodeToString(sum[:])+ext)
}

func NewCacheTee(cacheDir, trackURI, codec string, sampleRate, channels int, codecHeaderB64 string) (*CacheTee, error) {
	return NewCacheTeeWithDuration(cacheDir, trackURI, codec, sampleRate, channels, codecHeaderB64, 0)
}

func NewCacheTeeWithDuration(cacheDir, trackURI, codec string, sampleRate, channels int, codecHeaderB64 string, expectedDurS int) (*CacheTee, error) {
	c := strings.ToLower(codec)
	if c != "opus" && c != "flac" {
		return nil, fmt.Errorf("cache tee supports opus/flac only, got %q", codec)
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, err
	}
	final := CacheFilePath(cacheDir, trackURI, c)
	part := final + ".part"
	f, err := os.Create(part)
	if err != nil {
		return nil, err
	}
	bw := bufio.NewWriterSize(f, cacheTeeBufSize)
	ct := &CacheTee{
		cacheDir:      cacheDir,
		trackURI:      trackURI,
		codec:         c,
		sampleRate:    sampleRate,
		channels:      channels,
		expectedDurS:  expectedDurS,
		flacBlockSize: 4096,
		partPath:      part,
		finalPath:     final,
		file:          f,
		bw:            bw,
		writeCh:       make(chan []byte, cacheTeeChanCap),
		doneCh:        make(chan struct{}),
	}
	if c == "opus" {
		ow, err := NewOggOpusWriter(bw, 0, channels, sampleRate, 312)
		if err != nil {
			_ = f.Close()
			_ = os.Remove(part)
			return nil, err
		}
		ct.oggWriter = ow
	} else if c == "flac" {
		if codecHeaderB64 == "" {
			_ = f.Close()
			_ = os.Remove(part)
			return nil, fmt.Errorf("flac cache tee requires codec_header")
		}
		rawHdr, err := base64.StdEncoding.DecodeString(codecHeaderB64)
		if err != nil {
			_ = f.Close()
			_ = os.Remove(part)
			return nil, err
		}
		hdr := NormalizeFLACHeader(rawHdr)
		// Parse STREAMINFO min/max blocksize if available (bytes 8..11 after "fLaC" + 4-byte block hdr).
		if len(hdr) >= 12 {
			maxBS := int(hdr[10])<<8 | int(hdr[11])
			if maxBS >= 16 {
				ct.flacBlockSize = maxBS
			}
		}
		if _, err := bw.Write(hdr); err != nil {
			_ = f.Close()
			_ = os.Remove(part)
			return nil, err
		}
		ct.bytesOut += int64(len(hdr))
	}
	go ct.writerLoop()
	return ct, nil
}

// flacChunkEstimatedSamples counts FLAC frame sync headers (0xFF 0xF8/0xF9) and estimates samples.
func flacChunkEstimatedSamples(data []byte, blockSize int) uint64 {
	if blockSize < 16 {
		blockSize = 4096
	}
	if len(data) < 2 {
		return 0
	}
	// Check start of chunk for a FLAC frame sync code first (common case: 1 frame per chunk).
	if data[0] == 0xFF && (data[1]&0xFE) == 0xF8 {
		if len(data) >= 3 {
			if bs := parseFLACBlockSizeCode(data[2]>>4, blockSize); bs > 0 {
				return uint64(bs)
			}
		}
		return uint64(blockSize)
	}
	return 0
}

func parseFLACBlockSizeCode(code byte, defaultBS int) int {
	switch code {
	case 1:
		return 192
	case 2, 3, 4, 5:
		return 576 << (code - 2)
	case 8, 9, 10, 11, 12, 13, 14, 15:
		return 256 << (code - 8)
	default:
		return defaultBS
	}
}

func (ct *CacheTee) writerLoop() {
	defer close(ct.doneCh)
	for data := range ct.writeCh {
		ct.mu.Lock()
		if ct.poisoned || ct.bw == nil {
			ct.mu.Unlock()
			continue
		}
		ct.mu.Unlock()

		var err error
		var addSamples uint64
		if ct.codec == "opus" {
			dur, derr := opus.PacketDuration(data)
			if derr != nil || dur <= 0 {
				dur = 960 // default 20ms @ 48kHz
			}
			addSamples = uint64(dur)
			err = ct.oggWriter.WritePacket(data, uint64(dur), false)
		} else {
			addSamples = flacChunkEstimatedSamples(data, ct.flacBlockSize)
			_, err = ct.bw.Write(data)
		}
		ct.mu.Lock()
		if err != nil {
			ct.poisoned = true
		} else {
			ct.packets++
			ct.bytesOut += int64(len(data))
			ct.capturedSamples += addSamples
		}
		ct.mu.Unlock()
	}
}

// AddDecodedSamples records exact decoded PCM frames (at OutputSampleRate 48kHz).
func (ct *CacheTee) AddDecodedSamples(frames uint64) {
	if frames == 0 {
		return
	}
	ct.mu.Lock()
	ct.decodedSamples += frames
	ct.mu.Unlock()
}

func (ct *CacheTee) capturedSecondsLocked() float64 {
	if ct.decodedSamples > 0 {
		return float64(ct.decodedSamples) / float64(OutputSampleRate)
	}
	sr := ct.sampleRate
	if ct.codec == "opus" || sr <= 0 {
		sr = OutputSampleRate
	}
	if ct.capturedSamples > 0 {
		return float64(ct.capturedSamples) / float64(sr)
	}
	return 0
}

// Progress returns (bytesWritten, capturedSeconds, percent 0..100).
func (ct *CacheTee) Progress() (bytesWritten int64, capturedSec float64, percent int) {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	bytesWritten = ct.bytesOut
	capturedSec = ct.capturedSecondsLocked()
	if ct.finalized {
		return bytesWritten, capturedSec, 100
	}
	if ct.expectedDurS > 0 {
		if capturedSec > 0 {
			percent = int(capturedSec * 100.0 / float64(ct.expectedDurS))
		} else {
			estBPS := int64(16 * 1024) // opus ~128kbps
			if ct.codec == "flac" {
				estBPS = 115 * 1024 // flac ~920kbps
			}
			estTotal := int64(ct.expectedDurS) * estBPS
			if estTotal > 0 {
				percent = int(bytesWritten * 100 / estTotal)
			}
		}
		if percent < 0 {
			percent = 0
		}
		if percent > 99 {
			percent = 99
		}
	}
	return bytesWritten, capturedSec, percent
}

func (ct *CacheTee) TrackURI() string { return ct.trackURI }
func (ct *CacheTee) Codec() string    { return ct.codec }

// WriteChunk enqueues a copy of a raw encoded audio chunk without blocking the caller.
func (ct *CacheTee) WriteChunk(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	cp := make([]byte, len(data))
	copy(cp, data)

	ct.mu.Lock()
	defer ct.mu.Unlock()
	if ct.poisoned || ct.finalized || ct.chClosed {
		return nil
	}
	select {
	case ct.writeCh <- cp:
		return nil
	default:
		ct.poisoned = true
		return fmt.Errorf("cache tee buffer full")
	}
}

func (ct *CacheTee) closeAndWaitWriter() {
	ct.mu.Lock()
	if !ct.chClosed {
		ct.chClosed = true
		close(ct.writeCh)
	}
	ct.mu.Unlock()
	<-ct.doneCh
}

// Abort discards the incomplete .part file (called on skip/seek/disconnect).
func (ct *CacheTee) Abort() {
	ct.mu.Lock()
	ct.poisoned = true
	ct.mu.Unlock()
	ct.closeAndWaitWriter()

	ct.mu.Lock()
	defer ct.mu.Unlock()
	if ct.file != nil {
		_ = ct.file.Close()
		ct.file = nil
		ct.bw = nil
	}
	if ct.partPath != "" && !ct.finalized {
		_ = os.Remove(ct.partPath)
	}
}

// Finalize flushes pending writes, validates completeness, closes, and atomically moves
// the .part file to finalPath. Never overwrites a larger existing complete cache file.
func (ct *CacheTee) Finalize() (finalPath string, sizeBytes int64, ok bool, err error) {
	ct.closeAndWaitWriter()

	ct.mu.Lock()
	defer ct.mu.Unlock()
	cleanup := func() {
		if ct.file != nil {
			_ = ct.file.Close()
			ct.file = nil
			ct.bw = nil
		}
		if ct.partPath != "" && !ct.finalized {
			_ = os.Remove(ct.partPath)
		}
	}
	if ct.poisoned || ct.finalized || ct.file == nil || ct.packets == 0 {
		cleanup()
		return "", 0, false, nil
	}

	// Completion check when expected duration is known (>= 15s).
	if ct.expectedDurS >= 15 {
		capturedSec := ct.capturedSecondsLocked()
		if capturedSec > 0 && capturedSec < float64(ct.expectedDurS)*0.90 {
			logging.Warn("AUDIO", "refusing incomplete cache for %s: captured %.1fs / %ds (%.0f%%)",
				ct.trackURI, capturedSec, ct.expectedDurS, capturedSec*100.0/float64(ct.expectedDurS))
			cleanup()
			return "", 0, false, nil
		}
	}

	if ct.codec == "opus" && ct.oggWriter != nil {
		if ferr := ct.oggWriter.Finish(); ferr != nil {
			cleanup()
			return "", 0, false, ferr
		}
	}
	if ct.bw != nil {
		if ferr := ct.bw.Flush(); ferr != nil {
			cleanup()
			return "", 0, false, ferr
		}
	}
	_ = ct.file.Sync()
	var partSize int64
	if fi, serr := ct.file.Stat(); serr == nil {
		partSize = fi.Size()
	} else {
		partSize = ct.bytesOut
	}
	if err := ct.file.Close(); err != nil {
		ct.file = nil
		ct.bw = nil
		_ = os.Remove(ct.partPath)
		return "", 0, false, err
	}
	ct.file = nil
	ct.bw = nil

	// Never overwrite a larger existing complete cached file with a smaller one.
	if ct.expectedDurS >= 15 {
		if existing, serr := os.Stat(ct.finalPath); serr == nil && existing.Size() > 0 && partSize*110/100 < existing.Size() {
			logging.Warn("AUDIO", "keeping existing larger cache for %s (%d bytes > new %d bytes)",
				ct.trackURI, existing.Size(), partSize)
			_ = os.Remove(ct.partPath)
			return "", 0, false, nil
		}
	}

	if err := os.Rename(ct.partPath, ct.finalPath); err != nil {
		_ = os.Remove(ct.partPath)
		return "", 0, false, err
	}
	ct.finalized = true
	return ct.finalPath, partSize, true, nil
}

// CleanStalePartFiles removes leftover *.part files in cacheDir.
func CleanStalePartFiles(cacheDir string) int {
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		if strings.HasSuffix(ent.Name(), ".part") {
			if err := os.Remove(filepath.Join(cacheDir, ent.Name())); err == nil {
				removed++
			}
		}
	}
	return removed
}
