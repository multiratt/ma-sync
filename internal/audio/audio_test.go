package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tphakala/go-opus/opus"

	"ma-rocknix/internal/config"
	"ma-rocknix/internal/ma"
	"ma-rocknix/internal/sendspin"
	"ma-rocknix/internal/store"
)

func TestOggOpusWriteDecodeAndCacheTee(t *testing.T) {
	// Generate 200ms (10 frames of 20ms) 440Hz sine wave @ 48kHz stereo.
	enc, err := opus.NewEncoder(opus.EncoderConfig{
		SampleRate: 48000,
		Channels:   2,
		Bitrate:    96000,
	})
	if err != nil {
		t.Fatalf("opus.NewEncoder: %v", err)
	}
	dir := t.TempDir()
	tee, err := NewCacheTee(dir, "library://track/42", "opus", 48000, 2, "")
	if err != nil {
		t.Fatal(err)
	}

	const frameSamples = 960
	pcm := make([]int16, frameSamples*2)
	pktBuf := make([]byte, 4000)
	sampleIdx := 0
	for i := 0; i < 10; i++ {
		for s := 0; s < frameSamples; s++ {
			v := int16(12000 * math.Sin(2*math.Pi*440*float64(sampleIdx)/48000.0))
			pcm[s*2] = v
			pcm[s*2+1] = v
			sampleIdx++
		}
		n, err := enc.Encode(pcm, pktBuf)
		if err != nil {
			t.Fatalf("opus encode frame %d: %v", i, err)
		}
		if err := tee.WriteChunk(pktBuf[:n]); err != nil {
			t.Fatal(err)
		}
	}

	// Test streaming decoder on one Opus packet directly.
	sd, err := NewStreamDecoder("opus", 48000, 2, 16, "")
	if err != nil {
		t.Fatal(err)
	}
	n, _ := enc.Encode(pcm, pktBuf)
	decoded, err := sd.DecodeChunk(pktBuf[:n])
	if err != nil || len(decoded) == 0 {
		t.Fatalf("StreamDecoder opus failed: err=%v len=%d", err, len(decoded))
	}

	// Finalize CacheTee and decode the saved .ogg file back via pure-Go oggopus.Decoder.
	finalPath, sz, ok, err := tee.Finalize()
	if err != nil || !ok || sz == 0 {
		t.Fatalf("CacheTee Finalize failed: err=%v ok=%v sz=%d", err, ok, sz)
	}
	fr, err := OpenAudioFile(finalPath)
	if err != nil {
		t.Fatalf("OpenAudioFile(%s): %v", finalPath, err)
	}
	defer fr.Close()
	all, err := io.ReadAll(fr)
	if err != nil && err != io.EOF {
		t.Fatalf("read decoded oggopus: %v", err)
	}
	if len(all) < 4000 {
		t.Fatalf("expected substantial decoded PCM from cached .ogg, got %d bytes", len(all))
	}

	// Test Abort removes .part file.
	tee2, err := NewCacheTee(dir, "library://track/99", "opus", 48000, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = tee2.WriteChunk(pktBuf[:n])
	tee2.Abort()
	if _, err := os.Stat(CacheFilePath(dir, "library://track/99", "opus")); !os.IsNotExist(err) {
		t.Fatal("aborted track must not be finalized")
	}
	if _, err := os.Stat(CacheFilePath(dir, "library://track/99", "opus") + ".part"); !os.IsNotExist(err) {
		t.Fatal("aborted .part file must be removed")
	}
}

func TestWAVDecodeResampleAndGain(t *testing.T) {
	dir := t.TempDir()
	wavPath := filepath.Join(dir, "tone.wav")
	// 44.1kHz mono 16-bit PCM WAV (100ms)
	samples := make([]int16, 4410)
	for i := range samples {
		samples[i] = int16(10000 * math.Sin(2*math.Pi*440*float64(i)/44100.0))
	}
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+len(samples)*2))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(44100))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(44100*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(samples)*2))
	_ = binary.Write(&buf, binary.LittleEndian, samples)
	_ = os.WriteFile(wavPath, buf.Bytes(), 0o644)

	r, err := OpenAudioFile(wavPath)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	pcm, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	// Expect ~4800 stereo frames * 4 bytes = ~19200 bytes.
	if len(pcm) < 18000 || len(pcm) > 20500 {
		t.Fatalf("unexpected resampled stereo PCM size: %d", len(pcm))
	}
	if end := ApplyGainS16LE(pcm, 1.0, PerceptualVolumeGain(50, false)); end <= 0 || end >= 1 {
		t.Fatalf("unexpected perceptual gain: %f", end)
	}
}

func TestNormalizeFLACHeader(t *testing.T) {
	hdr := make([]byte, 42)
	copy(hdr[0:4], "fLaC")
	hdr[4] = 0x00 // STREAMINFO without last-metadata-block flag
	out := NormalizeFLACHeader(hdr)
	if out[4]&0x80 == 0 {
		t.Fatal("expected last-metadata-block bit 0x80 set")
	}
	if hdr[4]&0x80 != 0 {
		t.Fatal("input header must not be mutated")
	}
}

func TestSeekDeltaUpdatesPositionAndDebounce(t *testing.T) {
	e := &Engine{
		source:       "cloud",
		posS:         30,
		seekBasePosS: 30,
		durS:         200,
		localSeekTo:  -1,
		stopCh:       make(chan struct{}),
		chunkCh:      make(chan queuedChunk, 4),
		volCmdCh:     make(chan volReq, 4),
	}
	// Fake nil-safe test: verify clamping & debounced localSeekTo (80ms)
	e.source = "offline"
	e.SeekDelta(10)
	time.Sleep(120 * time.Millisecond)
	e.mu.Lock()
	gotPos, gotSeek := e.posS, e.localSeekTo
	e.mu.Unlock()
	if gotPos != 40 || gotSeek != 40 {
		t.Fatalf("expected posS=40 localSeekTo=40, got posS=%d localSeekTo=%d", gotPos, gotSeek)
	}
	e.SeekDelta(-50)
	time.Sleep(120 * time.Millisecond)
	e.mu.Lock()
	gotPos, gotSeek = e.posS, e.localSeekTo
	e.mu.Unlock()
	if gotPos != 0 || gotSeek != 0 {
		t.Fatalf("expected clamp to 0, got posS=%d localSeekTo=%d", gotPos, gotSeek)
	}
	e.SeekDelta(500)
	time.Sleep(120 * time.Millisecond)
	e.mu.Lock()
	gotPos, gotSeek = e.posS, e.localSeekTo
	e.mu.Unlock()
	if gotPos != 200 || gotSeek != 200 {
		t.Fatalf("expected clamp to 200, got posS=%d localSeekTo=%d", gotPos, gotSeek)
	}
}

type fakeSink struct {
	queued  uint32
	cleared int
	paused  bool
}

func (s *fakeSink) WritePCM([]byte) error { return nil }
func (s *fakeSink) Clear()                { s.cleared++; s.queued = 0 }
func (s *fakeSink) Pause(p bool)          { s.paused = p }
func (s *fakeSink) QueuedBytes() uint32   { return s.queued }
func (s *fakeSink) Close()                {}

func TestLivePosSubtractsQueuedAndPreviousSwitchesImmediately(t *testing.T) {
	sink := &fakeSink{queued: uint32(10 * pcmBytesPerSec)}
	e := &Engine{
		source:      "cloud",
		state:       StatePlaying,
		durS:        200,
		playedBytes: int64(25 * pcmBytesPerSec),
		sink:        sink,
		queue: []store.Track{
			{URI: "library://track/1", Name: "One"},
			{URI: "library://track/2", Name: "Two"},
		},
		queueIndex:  1,
		localSeekTo: -1,
		stopCh:      make(chan struct{}),
		chunkCh:     make(chan queuedChunk, 8),
		volCmdCh:    make(chan volReq, 4),
	}
	if got := e.computeLivePosLocked(); got != 15 {
		t.Fatalf("expected live pos=15s (25s fed - 10s queued), got %ds", got)
	}
	// Previous() with posS > 5 must immediately switch to index 0 and clear/pause old audio sink!
	e.posS = 45
	e.Previous()
	if e.queueIndex != 0 {
		t.Fatalf("expected Previous() to jump immediately to track 0, got index=%d", e.queueIndex)
	}
	if sink.cleared == 0 || !sink.paused {
		t.Fatalf("expected old audio cleared & paused immediately, cleared=%d paused=%v", sink.cleared, sink.paused)
	}
	if got := formatPlayError("filesystem_local--X://track/a.mp3", os.ErrNotExist); got == "" {
		t.Fatal("expected non-empty error message")
	}
	if got := formatPlayError("x", &simpleErr{"status 503: The provider is currently unavailable."}); got != "Provider unavailable on server" {
		t.Fatalf("unexpected 503 message: %q", got)
	}
}

type simpleErr struct{ s string }

func (e *simpleErr) Error() string { return e.s }

func TestCacheTeeRejectsIncompleteCaptureAndNetworkErrors(t *testing.T) {
	enc, err := opus.NewEncoder(opus.EncoderConfig{SampleRate: 48000, Channels: 2, Bitrate: 96000})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// Expected duration 200s, only write 0.2s -> Finalize must refuse!
	tee, err := NewCacheTeeWithDuration(dir, "library://track/500", "opus", 48000, 2, "", 200)
	if err != nil {
		t.Fatal(err)
	}
	pcm := make([]int16, 960*2)
	pkt := make([]byte, 4000)
	for i := 0; i < 10; i++ {
		n, _ := enc.Encode(pcm, pkt)
		_ = tee.WriteChunk(pkt[:n])
	}
	_, _, ok, ferr := tee.Finalize()
	if ferr != nil || ok {
		t.Fatalf("expected incomplete cache refused (ok=false), got ok=%v err=%v", ok, ferr)
	}
	if _, err := os.Stat(CacheFilePath(dir, "library://track/500", "opus")); !os.IsNotExist(err) {
		t.Fatal("incomplete cache file must not exist")
	}

	// Clean stale .part files
	_ = os.WriteFile(filepath.Join(dir, "orphan.flac.part"), []byte("junk"), 0o644)
	if cleaned := CleanStalePartFiles(dir); cleaned != 1 {
		t.Fatalf("expected 1 cleaned .part file, got %d", cleaned)
	}

	// Network errors map cleanly to OFFLINE
	if got := formatPlayError("library://track/1", context.DeadlineExceeded); got != "OFFLINE" {
		t.Fatalf("expected OFFLINE for DeadlineExceeded, got %q", got)
	}
	if got := formatPlayError("library://track/1", &simpleErr{`Post "https://ma": context deadline exceeded`}); got != "OFFLINE" {
		t.Fatalf("expected OFFLINE for timeout string, got %q", got)
	}

	// Monotonic display pos does not jitter backward during normal playback
	sink := &fakeSink{queued: uint32(2 * pcmBytesPerSec)}
	e := &Engine{
		source:        "cloud",
		state:         StatePlaying,
		durS:          200,
		playedBytes:   int64(22 * pcmBytesPerSec),
		lastShownPosS: 22,
		sink:          sink,
		localSeekTo:   -1,
		stopCh:        make(chan struct{}),
		chunkCh:       make(chan queuedChunk, 4),
		volCmdCh:      make(chan volReq, 4),
	}
	if got := e.computeLivePosLocked(); got != 22 {
		t.Fatalf("expected monotonic pos=22s (no jitter backward to 20s), got %ds", got)
	}
}

func TestPendingSeekMAEventAndWAVNativeSeek(t *testing.T) {
	// 1. pendingSeek locks position until server confirms target via scalar queue_time_updated event.
	e := &Engine{
		source:            "cloud",
		activePlayer:      "pl-test-01",
		state:             StatePlaying,
		durS:              240,
		pendingSeekActive: true,
		pendingSeekTarget: 90,
		pendingSeekOrigin: 10,
		pendingSeekUntil:  time.Now().Add(4 * time.Second),
		localSeekTo:       -1,
		stopCh:            make(chan struct{}),
		chunkCh:           make(chan queuedChunk, 4),
		volCmdCh:          make(chan volReq, 4),
	}
	if got := e.computeLivePosLocked(); got != 90 {
		t.Fatalf("expected pendingSeek locked at 90s, got %ds", got)
	}
	// Stale pre-seek update at 12s must NOT unlock pendingSeek.
	e.HandleMAEvent(ma.Event{
		Event:    "queue_time_updated",
		ObjectID: "pl-test-01",
		RawData:  json.RawMessage("12.4"),
	})
	if !e.pendingSeekActive || e.computeLivePosLocked() != 90 {
		t.Fatalf("stale event unlocked pendingSeek: active=%v pos=%d", e.pendingSeekActive, e.computeLivePosLocked())
	}
	// Confirming event at 89.8s unlocks pendingSeek and reports 89s.
	e.HandleMAEvent(ma.Event{
		Event:    "queue_time_updated",
		ObjectID: "pl-test-01",
		RawData:  json.RawMessage("89.8"),
	})
	if e.pendingSeekActive {
		t.Fatal("expected pendingSeek unlocked after target confirmation")
	}
	if got := e.computeLivePosLocked(); got != 89 {
		t.Fatalf("expected confirmed pos=89s, got %ds", got)
	}

	// 2. Native WAV SeekSec jumps immediately without reopening.
	dir := t.TempDir()
	wavPath := filepath.Join(dir, "seektest.wav")
	sr, ch, bps, secs := 48000, 2, 16, 4
	dataBytes := sr * ch * (bps / 8) * secs
	wav := make([]byte, 44+dataBytes)
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], uint32(36+dataBytes))
	copy(wav[8:12], "WAVE")
	copy(wav[12:16], "fmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16)
	binary.LittleEndian.PutUint16(wav[20:22], 1)
	binary.LittleEndian.PutUint16(wav[22:24], uint16(ch))
	binary.LittleEndian.PutUint32(wav[24:28], uint32(sr))
	binary.LittleEndian.PutUint32(wav[28:32], uint32(sr*ch*(bps/8)))
	binary.LittleEndian.PutUint16(wav[32:34], uint16(ch*(bps/8)))
	binary.LittleEndian.PutUint16(wav[34:36], uint16(bps))
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], uint32(dataBytes))
	// Stamp distinct sample value at t=2s.
	off2s := 44 + sr*ch*(bps/8)*2
	binary.LittleEndian.PutUint16(wav[off2s:off2s+2], uint16(12345))
	if err := os.WriteFile(wavPath, wav, 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := OpenAudioFile(wavPath)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	actual, ok, serr := r.SeekSec(2)
	if !ok || serr != nil || actual != 2 {
		t.Fatalf("WAV SeekSec(2) got actual=%d ok=%v err=%v", actual, ok, serr)
	}
	buf := make([]byte, 4)
	if _, rerr := r.Read(buf); rerr != nil {
		t.Fatal(rerr)
	}
	if s0 := int16(binary.LittleEndian.Uint16(buf[0:2])); s0 != 12345 {
		t.Fatalf("expected sample 12345 after WAV seek to 2s, got %d", s0)
	}
}

type countingSink struct {
	queued  uint32
	written int
	cleared int
	paused  bool
}

func (s *countingSink) WritePCM(p []byte) error {
	s.written += len(p)
	s.queued += uint32(len(p))
	return nil
}
func (s *countingSink) Clear()              { s.cleared++; s.queued = 0 }
func (s *countingSink) Pause(p bool)        { s.paused = p }
func (s *countingSink) QueuedBytes() uint32 { return s.queued }
func (s *countingSink) Close()              {}

func TestCloudTrackSwitchOnActiveStreamAndPartialClear(t *testing.T) {
	enc, err := opus.NewEncoder(opus.EncoderConfig{
		SampleRate: 48000,
		Channels:   2,
		Bitrate:    96000,
	})
	if err != nil {
		t.Fatal(err)
	}
	pcm := make([]int16, 960*2) // 20ms @ 48kHz stereo
	pktBuf := make([]byte, 4000)
	n, err := enc.Encode(pcm, pktBuf)
	if err != nil {
		t.Fatal(err)
	}
	opusPkt := append([]byte(nil), pktBuf[:n]...)
	opusFmt := sendspin.AudioFormat{Codec: "opus", SampleRate: 48000, Channels: 2, BitDepth: 16}

	// Case 1: Full stream/clear after haltCurrentPlaybackLocked WITHOUT stream/start.
	sink := &countingSink{}
	e := &Engine{
		source:      "cloud",
		state:       StatePlaying,
		durS:        200,
		sink:        sink,
		localSeekTo: -1,
		stopCh:      make(chan struct{}),
		chunkCh:     make(chan queuedChunk, 32),
		volCmdCh:    make(chan volReq, 4),
	}
	e.haltCurrentPlaybackLocked(true)
	e.mu.Lock()
	e.source = "cloud"
	e.state = StateBuffering
	e.expectingStream = true
	e.mu.Unlock()

	e.handleStreamClear(0, false)

	e.mu.Lock()
	awaitingAfterClear := e.awaitingStream
	gen1 := e.streamGen
	e.mu.Unlock()
	if awaitingAfterClear {
		t.Fatal("expected awaitingStream=false after full stream/clear during track switch")
	}

	// Feed 10 x 20ms Opus chunks = 200ms (> 140ms seekPrebufferBytes).
	for i := 0; i < 10; i++ {
		e.processAudioChunk(queuedChunk{
			gen: gen1,
			chunk: sendspin.AudioChunk{
				TimestampUS: int64(1000 + i*20_000),
				Data:        opusPkt,
				Format:      opusFmt,
			},
		})
	}
	if sink.written == 0 {
		t.Fatal("expected decoded PCM written to sink on reused active stream")
	}
	if sink.paused || e.state != StatePlaying {
		t.Fatalf("expected sink unpaused & StatePlaying after prebuffer, got paused=%v state=%s written=%d", sink.paused, e.state, sink.written)
	}

	// Case 2: In-stream partial clear (from_timestamp) only drops OLD-gen chunks >= fromTS.
	e.mu.Lock()
	prevGen := e.streamGen
	e.mu.Unlock()
	e.handleStreamClear(5000, true)

	before := sink.written
	// Old-gen chunk >= fromTS must be dropped.
	e.processAudioChunk(queuedChunk{
		gen:   prevGen,
		chunk: sendspin.AudioChunk{TimestampUS: 5000, Data: opusPkt, Format: opusFmt},
	})
	if sink.written != before {
		t.Fatalf("expected old-gen chunk >= fromTS dropped, wrote %d bytes", sink.written-before)
	}
	// Old-gen chunk < fromTS must be accepted.
	e.processAudioChunk(queuedChunk{
		gen:   prevGen,
		chunk: sendspin.AudioChunk{TimestampUS: 4999, Data: opusPkt, Format: opusFmt},
	})
	if sink.written <= before {
		t.Fatal("expected old-gen chunk < fromTS accepted")
	}
	afterKeep := sink.written
	// New-gen chunk >= fromTS must be accepted!
	e.mu.Lock()
	newGen := e.streamGen
	e.mu.Unlock()
	e.processAudioChunk(queuedChunk{
		gen:   newGen,
		chunk: sendspin.AudioChunk{TimestampUS: 5000, Data: opusPkt, Format: opusFmt},
	})
	if sink.written <= afterKeep {
		t.Fatal("expected new-gen replacement chunk >= fromTS accepted")
	}
}

func TestNoChunkDropOnOpusLowBurstAndSDLQueuePosCompensation(t *testing.T) {
	// 1. Verify 1000-chunk opus_low burst queues with zero drops on chunkQueueCap=2048.
	e := &Engine{
		source:      "cloud",
		state:       StatePlaying,
		durS:        240,
		streamGen:   1,
		metaValid:   true,
		metaPosMS:   20_000,
		metaLocalAt: time.Now(),
		metaSpeed:   1000,
		sink:        &fakeSink{queued: uint32(1 * pcmBytesPerSec)},
		localSeekTo: -1,
		stopCh:      make(chan struct{}),
		chunkCh:     make(chan queuedChunk, chunkQueueCap),
		volCmdCh:    make(chan volReq, 4),
	}
	if cap(e.chunkCh) != 2048 {
		t.Fatalf("expected chunkQueueCap=2048, got %d", cap(e.chunkCh))
	}
	for i := 0; i < 1000; i++ {
		e.handleAudioChunk(sendspin.AudioChunk{TimestampUS: int64(i * 20_000), Data: []byte{byte(i)}})
	}
	if len(e.chunkCh) != 1000 {
		t.Fatalf("expected all 1000 burst chunks retained without dropping, got %d", len(e.chunkCh))
	}

	// 2. Verify computeLivePosLocked subtracts SDL queued audio latency from Sendspin metadata progress.
	gotPos := e.computeLivePosLocked()
	if gotPos != 19 {
		t.Fatalf("expected pos=19s (20s meta - 1s SDL queued), got %ds", gotPos)
	}
}

func TestChunkTimestampLockAndLiveRadioNoSeek(t *testing.T) {
	// 1. Sample-accurate chunk timestamp lock cancels clock offset and subtracts SDL queue latency.
	e := &Engine{
		source:               "cloud",
		state:                StatePlaying,
		durS:                 240,
		metaValid:            true,
		metaPosMS:            30_000,
		metaServerTSUS:       900_000_000_000, // arbitrary server monotonic epoch
		metaSpeed:            1000,
		hasWrittenChunkTS:    true,
		lastWrittenChunkTSUS: 900_012_500_000, // +12.5s of audio written in server clock domain
		sink:                 &fakeSink{queued: uint32(pcmBytesPerSec / 2)}, // 0.5s still queued in SDL
		localSeekTo:          -1,
		stopCh:               make(chan struct{}),
		chunkCh:              make(chan queuedChunk, 8),
		volCmdCh:             make(chan volReq, 4),
	}
	// Expected: 30.0s + 12.5s - 0.5s = 42.0s
	if got := e.computeLivePosLocked(); got != 42 {
		t.Fatalf("expected chunk-timestamp locked pos=42s, got %ds", got)
	}

	// 2. Live Radio (durS == 0): SeekDelta is a no-op and does not set pendingSeekActive or error.
	live := &Engine{
		source:      "cloud",
		state:       StatePlaying,
		durS:        0,
		playedBytes: int64(15 * pcmBytesPerSec),
		sink:        &fakeSink{queued: uint32(pcmBytesPerSec)},
		localSeekTo: -1,
		stopCh:      make(chan struct{}),
		chunkCh:     make(chan queuedChunk, 8),
		volCmdCh:    make(chan volReq, 4),
	}
	if got := live.computeLivePosLocked(); got != 14 {
		t.Fatalf("expected live radio elapsed=14s, got %ds", got)
	}
	live.SeekDelta(10)
	if live.pendingSeekActive || live.seeking {
		t.Fatal("expected SeekDelta to be ignored for live radio (durS==0)")
	}
}

func TestShuffleRepeatOffStopsWithoutRepeatingAndNextPrevFollowOrder(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default(dir)
	cfg.Shuffle = true
	cfg.RepeatMode = "off"
	e := NewEngine(cfg, nil, ma.NewClient("", "", false), func() bool { return false })
	defer e.Close()

	tracks := []store.Track{
		{URI: "t:0", Name: "Zero"},
		{URI: "t:1", Name: "One"},
		{URI: "t:2", Name: "Two"},
		{URI: "t:3", Name: "Three"},
		{URI: "t:4", Name: "Four"},
	}
	e.mu.Lock()
	e.queue = tracks
	e.queueIndex = 2
	e.rebuildPlayOrderLocked(true)
	order := append([]int(nil), e.playOrder...)
	if len(order) != len(tracks) || order[0] != 2 || e.orderPos != 0 {
		e.mu.Unlock()
		t.Fatalf("invalid shuffle playOrder=%v orderPos=%d", order, e.orderPos)
	}
	e.state = StatePlaying
	e.mu.Unlock()

	seen := map[int]bool{2: true}
	for step := 1; step < len(tracks); step++ {
		e.advanceOnTrackEnd()
		e.mu.Lock()
		idx := e.queueIndex
		e.mu.Unlock()
		if seen[idx] {
			t.Fatalf("shuffle repeated track idx=%d before completing cycle (order=%v)", idx, order)
		}
		seen[idx] = true
		if idx != order[step] {
			t.Fatalf("step %d got idx=%d want order=%d", step, idx, order[step])
		}
	}
	// After the last track with repeat == "off", engine MUST stop cleanly.
	e.advanceOnTrackEnd()
	if snap := e.Snapshot(); snap.State != StateStopped {
		t.Fatalf("expected StateStopped at end of shuffle queue with repeat=off, got %s", snap.State)
	}

	// Verify Next / Previous follow playOrder deterministically.
	e.mu.Lock()
	e.orderPos = 1
	e.queueIndex = e.playOrder[1]
	wantNext := e.playOrder[2]
	wantPrev := e.playOrder[1]
	e.mu.Unlock()
	e.Next()
	if got := e.Snapshot().QueueIndex; got != wantNext {
		t.Fatalf("Next() got idx=%d want %d", got, wantNext)
	}
	e.Previous()
	if got := e.Snapshot().QueueIndex; got != wantPrev {
		t.Fatalf("Previous() got idx=%d want %d", got, wantPrev)
	}
}

func TestSwitchPlayerTransferAndSeparateAndDedupeHelpers(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default(dir)
	cfg.DeviceName = "Anbernic RG353V"
	e := NewEngine(cfg, nil, ma.NewClient("", "", false), func() bool { return false })
	defer e.Close()

	e.mu.Lock()
	e.resolvedPlayerID = "pl-self-01"
	e.mu.Unlock()

	// Dedupe helpers
	selfP := ma.PlayerState{PlayerID: "pl-self-01", Name: "Anbernic RG353V", Provider: "sendspin", Available: true}
	if !e.IsThisDevicePlayer(selfP) {
		t.Fatal("expected resolved self player recognized")
	}
	uuidP := ma.PlayerState{
		PlayerID:   "pl-other",
		Provider:   "sendspin",
		DeviceInfo: &ma.PlayerDeviceInfo{Identifiers: map[string]string{"uuid": cfg.ClientID}},
	}
	if !e.IsThisDevicePlayer(uuidP) {
		t.Fatal("expected ClientID uuid match recognized as self")
	}
	staleP := ma.PlayerState{
		PlayerID:    "pl-stale",
		DisplayName: "Anbernic RG353V (Sync)",
		Provider:    "sendspin",
		Available:   false,
		DeviceInfo:  &ma.PlayerDeviceInfo{Model: "MA-Sync ROCKNIX"},
	}
	if !e.IsStaleSelfDuplicate(staleP) {
		t.Fatal("expected offline stale MA-Sync duplicate detected")
	}
	otherPhone := ma.PlayerState{
		PlayerID:    "phone-1",
		DisplayName: "My Phone",
		Provider:    "sendspin",
		Available:   false,
		DeviceInfo:  &ma.PlayerDeviceInfo{Model: "Mobile Application"},
	}
	if e.IsStaleSelfDuplicate(otherPhone) {
		t.Fatal("must not hide other offline sendspin devices")
	}

	// SwitchPlayer separate resets playback cleanly without sending raw ClientID.
	e.mu.Lock()
	e.activePlayer = "remote-spk-1"
	e.playerName = "Living Room"
	e.source = "remote"
	e.state = StatePlaying
	e.queue = []store.Track{{URI: "library://track/1", Name: "Song"}}
	e.queueIndex = 0
	e.mu.Unlock()

	e.SwitchPlayer("pl-self-01", "Anbernic RG353V", false)
	snap := e.Snapshot()
	if snap.ActivePlayer != "" || snap.PlayerName != "This Device" || snap.State != StateStopped || snap.Source != "" {
		t.Fatalf("expected normalized clean reset on separate switch to self, got %+v", snap)
	}
	if got := e.currentCloudQueueID(); got != "pl-self-01" {
		t.Fatalf("expected currentCloudQueueID()=pl-self-01, got %q", got)
	}

	// Ensure unresolved local queue never returns raw ClientID.
	e.mu.Lock()
	e.resolvedPlayerID = ""
	e.mu.Unlock()
	if got := e.currentCloudQueueID(); got != "" {
		t.Fatalf("expected empty queue ID when unresolved (never raw ClientID), got %q", got)
	}
}

func TestAttachSessionAndRemoteLiveRadioNoSeek(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default(dir)
	e := NewEngine(cfg, nil, ma.NewClient("", "", false), func() bool { return false })
	defer e.Close()

	e.AttachSession(ActiveSession{
		QueueID:    "remote-q1",
		PlayerID:   "remote-q1",
		PlayerName: "Kitchen Speaker",
		State:      "playing",
		Track:      store.Track{URI: "library://radio/2", Name: "Jazz Live", DurationS: 0},
		ElapsedS:   45,
		DurationS:  0,
		Volume:     62,
	})
	snap := e.Snapshot()
	if snap.ActivePlayer != "remote-q1" || snap.PlayerName != "Kitchen Speaker" || snap.Source != "remote" || snap.State != StatePlaying || snap.Volume != 62 {
		t.Fatalf("unexpected attached session snapshot: %+v", snap)
	}
	// Remote live radio seek must be a no-op.
	e.SeekDelta(10)
	if e.pendingSeekActive || e.seeking {
		t.Fatal("expected remote live radio SeekDelta to be ignored")
	}
}
