package audio

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/hajimehoshi/go-mp3"
	"github.com/jfreymuth/oggvorbis"
	"github.com/mewkiz/flac"
	"github.com/tphakala/go-opus/oggopus"
	"github.com/tphakala/go-opus/opus"
)

const OutputSampleRate = 48000
const OutputChannels = 2

// StreamDecoder decodes Sendspin streaming chunks (Opus / FLAC / PCM) into 48kHz stereo S16LE bytes.
type StreamDecoder struct {
	codec      string
	sampleRate int
	channels   int
	bitDepth   int
	opusDec    *opus.Decoder
	opusBuf    []int16
	flacHdr    []byte
}

func NewStreamDecoder(codec string, sampleRate, channels, bitDepth int, codecHeaderB64 string) (*StreamDecoder, error) {
	if sampleRate <= 0 {
		sampleRate = 48000
	}
	if channels < 1 || channels > 2 {
		channels = 2
	}
	if bitDepth <= 0 {
		bitDepth = 16
	}
	sd := &StreamDecoder{
		codec:      strings.ToLower(codec),
		sampleRate: sampleRate,
		channels:   channels,
		bitDepth:   bitDepth,
	}
	switch sd.codec {
	case "opus":
		dec, err := opus.NewDecoder(OutputSampleRate, channels)
		if err != nil {
			return nil, fmt.Errorf("opus decoder: %w", err)
		}
		sd.opusDec = dec
		sd.opusBuf = make([]int16, 5760*channels) // max 120ms @ 48kHz
	case "flac":
		if codecHeaderB64 != "" {
			hdr, err := base64.StdEncoding.DecodeString(codecHeaderB64)
			if err != nil {
				return nil, fmt.Errorf("decode flac codec_header: %w", err)
			}
			sd.flacHdr = NormalizeFLACHeader(hdr)
		}
	case "pcm":
	default:
		return nil, fmt.Errorf("unsupported stream codec %q", codec)
	}
	return sd, nil
}

// NormalizeFLACHeader ensures the last-metadata-block flag (0x80) is set on byte 4
// of a 42-byte fLaC+STREAMINFO header so standard FLAC decoders accept it cleanly.
func NormalizeFLACHeader(hdr []byte) []byte {
	out := append([]byte(nil), hdr...)
	if len(out) >= 5 && string(out[0:4]) == "fLaC" {
		out[4] |= 0x80
	}
	return out
}

func (d *StreamDecoder) DecodeChunk(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, nil
	}
	switch d.codec {
	case "opus":
		n, err := d.opusDec.Decode(data, d.opusBuf)
		if err != nil {
			return nil, err
		}
		if n <= 0 {
			return nil, nil
		}
		samples := d.opusBuf[:n*d.channels]
		out := int16ToStereo48kBytes(samples, OutputSampleRate, d.channels)
		return out, nil

	case "pcm":
		samples := decodePCMSamples(data, d.bitDepth)
		return int16ToStereo48kBytes(samples, d.sampleRate, d.channels), nil

	case "flac":
		if len(d.flacHdr) == 0 {
			return nil, fmt.Errorf("flac chunk missing codec_header")
		}
		var buf bytes.Buffer
		buf.Write(d.flacHdr)
		buf.Write(data)
		st, err := flac.New(&buf)
		if err != nil {
			return nil, err
		}
		var samples []int16
		bps := int(st.Info.BitsPerSample)
		nch := int(st.Info.NChannels)
		for {
			fr, err := st.ParseNext()
			if err == io.EOF {
				break
			}
			if err != nil {
				break
			}
			for i := 0; i < len(fr.Subframes[0].Samples); i++ {
				for ch := 0; ch < nch; ch++ {
					s := fr.Subframes[ch].Samples[i]
					samples = append(samples, shiftToInt16(s, bps))
				}
			}
		}
		if len(samples) == 0 {
			return nil, nil
		}
		return int16ToStereo48kBytes(samples, int(st.Info.SampleRate), nch), nil
	}
	return nil, fmt.Errorf("unsupported codec %q", d.codec)
}

func decodePCMSamples(data []byte, bitDepth int) []int16 {
	switch bitDepth {
	case 24:
		n := len(data) / 3
		out := make([]int16, n)
		for i := 0; i < n; i++ {
			b0 := uint32(data[i*3])
			b1 := uint32(data[i*3+1])
			b2 := uint32(data[i*3+2])
			v := int32((b2<<24)|(b1<<16)|(b0<<8)) >> 16
			out[i] = int16(v)
		}
		return out
	case 32:
		n := len(data) / 4
		out := make([]int16, n)
		for i := 0; i < n; i++ {
			v := int32(binary.LittleEndian.Uint32(data[i*4 : i*4+4]))
			out[i] = int16(v >> 16)
		}
		return out
	default: // 16-bit
		n := len(data) / 2
		out := make([]int16, n)
		for i := 0; i < n; i++ {
			out[i] = int16(binary.LittleEndian.Uint16(data[i*2 : i*2+2]))
		}
		return out
	}
}

func shiftToInt16(sample int32, bps int) int16 {
	if bps > 16 {
		return int16(sample >> (bps - 16))
	}
	if bps < 16 {
		return int16(sample << (16 - bps))
	}
	return int16(sample)
}

// int16ToStereo48kBytes upmixes mono->stereo and linearly resamples to 48000 Hz S16LE.
func int16ToStereo48kBytes(samples []int16, srcRate, srcChannels int) []byte {
	if len(samples) == 0 || srcChannels <= 0 || srcRate <= 0 {
		return nil
	}
	framesIn := len(samples) / srcChannels
	if framesIn == 0 {
		return nil
	}
	// Fast path: already 48kHz stereo.
	if srcRate == OutputSampleRate && srcChannels == OutputChannels {
		out := make([]byte, framesIn*4)
		for i := 0; i < framesIn*2; i++ {
			binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(samples[i]))
		}
		return out
	}

	ratio := float64(srcRate) / float64(OutputSampleRate)
	framesOut := int(float64(framesIn) / ratio)
	if framesOut <= 0 {
		return nil
	}
	out := make([]byte, framesOut*4)
	getLR := func(frame int) (int16, int16) {
		if frame < 0 {
			frame = 0
		}
		if frame >= framesIn {
			frame = framesIn - 1
		}
		base := frame * srcChannels
		l := samples[base]
		r := l
		if srcChannels >= 2 {
			r = samples[base+1]
		}
		return l, r
	}
	for i := 0; i < framesOut; i++ {
		pos := float64(i) * ratio
		idx := int(pos)
		frac := pos - float64(idx)
		l0, r0 := getLR(idx)
		l1, r1 := getLR(idx + 1)
		l := int16(float64(l0)*(1-frac) + float64(l1)*frac)
		r := int16(float64(r0)*(1-frac) + float64(r1)*frac)
		binary.LittleEndian.PutUint16(out[i*4:i*4+2], uint16(l))
		binary.LittleEndian.PutUint16(out[i*4+2:i*4+4], uint16(r))
	}
	return out
}

// FilePCMReader streams decoded 48kHz stereo S16LE PCM from a local audio file.
type FilePCMReader interface {
	io.ReadCloser
	SampleRate() int
	DurationS() int
	Codec() string
	// SeekSec jumps to sec seconds. Returns supported=false when the container/decoder cannot seek natively.
	SeekSec(sec int) (actualSec int, supported bool, err error)
}

// OpenAudioFile opens .ogg/.opus, .flac, .mp3, .vorbis, .wav (or falls back to ffmpeg for .m4a/.aac).
func OpenAudioFile(path string) (FilePCMReader, error) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".opus":
		return openOggOpusFile(path)
	case ".ogg":
		if r, err := openOggOpusFile(path); err == nil {
			return r, nil
		}
		return openOggVorbisFile(path)
	case ".flac":
		return openFLACFile(path)
	case ".mp3":
		return openMP3File(path)
	case ".wav":
		return openWAVFile(path)
	default:
		if _, err := exec.LookPath("ffmpeg"); err == nil {
			return openFFmpegFile(path)
		}
		return nil, fmt.Errorf("unsupported audio format %q (install ffmpeg for m4a/aac)", ext)
	}
}

type simpleFileReader struct {
	codec     string
	srcRate   int
	srcCh     int
	durationS int
	readChunk func() ([]byte, error)
	seekFn    func(sec int) (int, error)
	closeFn   func() error
	pending   []byte
}

func (r *simpleFileReader) Read(p []byte) (int, error) {
	for len(r.pending) == 0 {
		chunk, err := r.readChunk()
		if len(chunk) > 0 {
			r.pending = chunk
			break
		}
		if err != nil {
			return 0, err
		}
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}
func (r *simpleFileReader) Close() error    { return r.closeFn() }
func (r *simpleFileReader) SampleRate() int { return r.srcRate }
func (r *simpleFileReader) DurationS() int  { return r.durationS }
func (r *simpleFileReader) Codec() string   { return r.codec }
func (r *simpleFileReader) SeekSec(sec int) (int, bool, error) {
	if r.seekFn == nil {
		return 0, false, nil
	}
	if sec < 0 {
		sec = 0
	}
	if r.durationS > 0 && sec > r.durationS {
		sec = r.durationS
	}
	actual, err := r.seekFn(sec)
	if err != nil {
		return 0, false, err
	}
	r.pending = nil
	return actual, true, nil
}

func openOggOpusFile(path string) (FilePCMReader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	dec, err := oggopus.NewDecoder(f)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	info := dec.Info()
	ch := int(info.Channels)
	if ch <= 0 {
		ch = 2
	}
	rawBuf := make([]byte, 4096)
	return &simpleFileReader{
		codec:   "opus",
		srcRate: oggopus.OutputSampleRate,
		srcCh:   ch,
		readChunk: func() ([]byte, error) {
			n, err := dec.Read(rawBuf)
			if n > 0 {
				if ch == 2 {
					cp := make([]byte, n)
					copy(cp, rawBuf[:n])
					return cp, nil
				}
				return int16ToStereo48kBytes(decodePCMSamples(rawBuf[:n], 16), oggopus.OutputSampleRate, ch), nil
			}
			return nil, err
		},
		closeFn: f.Close,
	}, nil
}

func openOggVorbisFile(path string) (FilePCMReader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	dec, err := oggvorbis.NewReader(f)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	sr := dec.SampleRate()
	ch := dec.Channels()
	dur := 0
	if sr > 0 && ch > 0 {
		dur = int(dec.Length() / int64(sr*ch))
	}
	fbuf := make([]float32, 4096)
	return &simpleFileReader{
		codec:     "vorbis",
		srcRate:   sr,
		srcCh:     ch,
		durationS: dur,
		seekFn: func(sec int) (int, error) {
			if sr <= 0 {
				return 0, fmt.Errorf("invalid sample rate")
			}
			target := int64(sec) * int64(sr)
			if err := dec.SetPosition(target); err != nil {
				return 0, err
			}
			return sec, nil
		},
		readChunk: func() ([]byte, error) {
			n, err := dec.Read(fbuf)
			if n > 0 {
				s16 := make([]int16, n)
				for i := 0; i < n; i++ {
					v := fbuf[i]
					if v > 1 {
						v = 1
					} else if v < -1 {
						v = -1
					}
					s16[i] = int16(v * 32767)
				}
				return int16ToStereo48kBytes(s16, sr, ch), nil
			}
			return nil, err
		},
		closeFn: f.Close,
	}, nil
}

func openFLACFile(path string) (FilePCMReader, error) {
	st, err := flac.ParseFile(path)
	if err != nil {
		return nil, err
	}
	sr := int(st.Info.SampleRate)
	ch := int(st.Info.NChannels)
	bps := int(st.Info.BitsPerSample)
	dur := 0
	if sr > 0 {
		dur = int(st.Info.NSamples / uint64(sr))
	}
	return &simpleFileReader{
		codec:     "flac",
		srcRate:   sr,
		srcCh:     ch,
		durationS: dur,
		seekFn: func(sec int) (int, error) {
			if sr <= 0 {
				return 0, fmt.Errorf("invalid sample rate")
			}
			target := uint64(sec) * uint64(sr)
			if st.Info.NSamples > 0 && target >= st.Info.NSamples {
				target = st.Info.NSamples - 1
			}
			actualSample, err := st.Seek(target)
			if err != nil {
				return 0, err
			}
			return int(actualSample / uint64(sr)), nil
		},
		readChunk: func() ([]byte, error) {
			fr, err := st.ParseNext()
			if err != nil {
				return nil, err
			}
			ns := len(fr.Subframes[0].Samples)
			s16 := make([]int16, 0, ns*ch)
			for i := 0; i < ns; i++ {
				for c := 0; c < ch; c++ {
					s16 = append(s16, shiftToInt16(fr.Subframes[c].Samples[i], bps))
				}
			}
			return int16ToStereo48kBytes(s16, sr, ch), nil
		},
		closeFn: st.Close,
	}, nil
}

func openMP3File(path string) (FilePCMReader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	dec, err := mp3.NewDecoder(f)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	sr := dec.SampleRate()
	dur := 0
	if sr > 0 {
		dur = int(dec.Length() / int64(sr*4))
	}
	buf := make([]byte, 8192)
	return &simpleFileReader{
		codec:     "mp3",
		srcRate:   sr,
		srcCh:     2,
		durationS: dur,
		seekFn: func(sec int) (int, error) {
			if sr <= 0 {
				return 0, fmt.Errorf("invalid sample rate")
			}
			// go-mp3 yields 16-bit stereo samples at srcRate (4 bytes/frame).
			off := int64(sec) * int64(sr) * 4
			if l := dec.Length(); l > 0 && off >= l {
				off = (l - 4) &^ 3
				if off < 0 {
					off = 0
				}
			}
			actual, err := dec.Seek(off, io.SeekStart)
			if err != nil {
				return 0, err
			}
			return int(actual / int64(sr*4)), nil
		},
		readChunk: func() ([]byte, error) {
			n, err := dec.Read(buf)
			if n > 0 {
				return int16ToStereo48kBytes(decodePCMSamples(buf[:n], 16), sr, 2), nil
			}
			return nil, err
		},
		closeFn: f.Close,
	}, nil
}

func openWAVFile(path string) (FilePCMReader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	hdr := make([]byte, 44)
	if _, err := io.ReadFull(f, hdr); err != nil {
		_ = f.Close()
		return nil, err
	}
	if string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		_ = f.Close()
		return nil, fmt.Errorf("invalid WAV header")
	}
	ch := int(binary.LittleEndian.Uint16(hdr[22:24]))
	sr := int(binary.LittleEndian.Uint32(hdr[24:28]))
	bps := int(binary.LittleEndian.Uint16(hdr[34:36]))
	dataSz := int64(binary.LittleEndian.Uint32(hdr[40:44]))
	dur := 0
	if sr > 0 && ch > 0 && bps > 0 {
		dur = int(dataSz / int64(sr*ch*(bps/8)))
	}
	buf := make([]byte, 8192)
	return &simpleFileReader{
		codec:     "wav",
		srcRate:   sr,
		srcCh:     ch,
		durationS: dur,
		seekFn: func(sec int) (int, error) {
			frameBytes := int64(ch * (bps / 8))
			if sr <= 0 || frameBytes <= 0 {
				return 0, fmt.Errorf("invalid wav format")
			}
			off := int64(sec) * int64(sr) * frameBytes
			if dataSz > 0 && off >= dataSz {
				off = dataSz - frameBytes
				if off < 0 {
					off = 0
				}
			}
			off = (off / frameBytes) * frameBytes
			pos, err := f.Seek(44+off, io.SeekStart)
			if err != nil {
				return 0, err
			}
			return int((pos - 44) / (int64(sr) * frameBytes)), nil
		},
		readChunk: func() ([]byte, error) {
			n, err := f.Read(buf)
			if n > 0 {
				return int16ToStereo48kBytes(decodePCMSamples(buf[:n], bps), sr, ch), nil
			}
			return nil, err
		},
		closeFn: f.Close,
	}, nil
}

func openFFmpegFile(path string) (FilePCMReader, error) {
	cmd := exec.Command("ffmpeg", "-v", "quiet", "-i", path, "-f", "s16le", "-acodec", "pcm_s16le", "-ar", "48000", "-ac", "2", "pipe:1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	buf := make([]byte, 8192)
	return &simpleFileReader{
		codec:   strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), "."),
		srcRate: OutputSampleRate,
		srcCh:   2,
		readChunk: func() ([]byte, error) {
			n, err := stdout.Read(buf)
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				return cp, nil
			}
			return nil, err
		},
		closeFn: func() error {
			_ = stdout.Close()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
			return nil
		},
	}, nil
}

// PerceptualVolumeGain converts 0..100 volume to linear gain using Sendspin Spec §12 curve.
func PerceptualVolumeGain(vol int, muted bool) float64 {
	if muted || vol <= 0 {
		return 0
	}
	if vol >= 100 {
		return 1
	}
	return math.Pow(float64(vol)/100.0, 1.5)
}

// ApplyGainS16LE scales S16LE stereo PCM bytes in place using a smooth per-sample ramp.
func ApplyGainS16LE(pcm []byte, startGain, targetGain float64) float64 {
	n := len(pcm) / 2
	if n == 0 {
		return targetGain
	}
	if startGain == 1.0 && targetGain == 1.0 {
		return 1.0
	}
	if startGain == 0.0 && targetGain == 0.0 {
		clear(pcm)
		return 0.0
	}
	step := (targetGain - startGain) / float64(n)
	g := startGain
	for i := 0; i < n; i++ {
		s := int16(binary.LittleEndian.Uint16(pcm[i*2 : i*2+2]))
		v := float64(s) * g
		if v > 32767 {
			v = 32767
		} else if v < -32768 {
			v = -32768
		}
		binary.LittleEndian.PutUint16(pcm[i*2:i*2+2], uint16(int16(v)))
		g += step
	}
	return targetGain
}
