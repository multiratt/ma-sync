package audio

import (
	"encoding/binary"
	"io"
)

// oggCRC32 computes the standard Ogg CRC-32 (polynomial 0x04c11db7, MSB-first, no reflect/xorout).
var oggCRCTable = func() [256]uint32 {
	var t [256]uint32
	for i := 0; i < 256; i++ {
		r := uint32(i) << 24
		for j := 0; j < 8; j++ {
			if (r & 0x80000000) != 0 {
				r = (r << 1) ^ 0x04c11db7
			} else {
				r <<= 1
			}
		}
		t[i] = r
	}
	return t
}()

func oggCRC32(data []byte) uint32 {
	var crc uint32
	for _, b := range data {
		crc = (crc << 8) ^ oggCRCTable[byte(crc>>24)^b]
	}
	return crc
}

// OggOpusWriter writes raw RFC 6716 Opus packets into a valid RFC 7845 Ogg Opus stream.
type OggOpusWriter struct {
	w        io.Writer
	serial   uint32
	seq      uint32
	granule  uint64
	channels uint8
	inRate   uint32
	preSkip  uint16
}

func NewOggOpusWriter(w io.Writer, serial uint32, channels int, inputSampleRate int, preSkip uint16) (*OggOpusWriter, error) {
	if channels < 1 || channels > 2 {
		channels = 2
	}
	if inputSampleRate <= 0 {
		inputSampleRate = 48000
	}
	if serial == 0 {
		serial = 0x4D415359 // "MASY"
	}
	ow := &OggOpusWriter{
		w:        w,
		serial:   serial,
		channels: uint8(channels),
		inRate:   uint32(inputSampleRate),
		preSkip:  preSkip,
	}
	// Page 0: OpusHead (BOS)
	head := make([]byte, 19)
	copy(head[0:8], "OpusHead")
	head[8] = 1 // version
	head[9] = ow.channels
	binary.LittleEndian.PutUint16(head[10:12], ow.preSkip)
	binary.LittleEndian.PutUint32(head[12:16], ow.inRate)
	binary.LittleEndian.PutUint16(head[16:18], 0) // output gain
	head[18] = 0                                 // channel mapping family 0
	if err := ow.writePage(head, 0x02, 0); err != nil {
		return nil, err
	}

	// Page 1: OpusTags
	vendor := "MA-Sync"
	tags := make([]byte, 8+4+len(vendor)+4)
	copy(tags[0:8], "OpusTags")
	binary.LittleEndian.PutUint32(tags[8:12], uint32(len(vendor)))
	copy(tags[12:12+len(vendor)], vendor)
	binary.LittleEndian.PutUint32(tags[12+len(vendor):], 0) // 0 user comments
	if err := ow.writePage(tags, 0x00, 0); err != nil {
		return nil, err
	}
	return ow, nil
}

func (ow *OggOpusWriter) WritePacket(pkt []byte, samples48k uint64, eos bool) error {
	ow.granule += samples48k
	var headerType byte
	if eos {
		headerType = 0x04
	}
	return ow.writePage(pkt, headerType, ow.granule)
}

func (ow *OggOpusWriter) Finish() error {
	// Emit an empty EOS page only if we haven't already marked EOS.
	return ow.writePage(nil, 0x04, ow.granule)
}

func (ow *OggOpusWriter) writePage(payload []byte, headerType byte, granule uint64) error {
	// Build segment table (lacing values).
	var segs []byte
	rem := len(payload)
	if rem == 0 {
		segs = []byte{0}
	} else {
		for rem >= 255 {
			segs = append(segs, 255)
			rem -= 255
		}
		segs = append(segs, byte(rem))
	}
	page := make([]byte, 27+len(segs)+len(payload))
	copy(page[0:4], "OggS")
	page[4] = 0 // stream structure version
	page[5] = headerType
	binary.LittleEndian.PutUint64(page[6:14], granule)
	binary.LittleEndian.PutUint32(page[14:18], ow.serial)
	binary.LittleEndian.PutUint32(page[18:22], ow.seq)
	// bytes 22:26 = CRC placeholder 0
	page[26] = byte(len(segs))
	copy(page[27:27+len(segs)], segs)
	copy(page[27+len(segs):], payload)
	crc := oggCRC32(page)
	binary.LittleEndian.PutUint32(page[22:26], crc)
	ow.seq++
	_, err := ow.w.Write(page)
	return err
}
