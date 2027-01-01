package sendspin

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/flynn/noise"
)

const (
	NoiseSuiteChaCha = "25519_ChaChaPoly_SHA256"

	BinaryTypeJSON     byte = 0
	BinaryTypeFragment byte = 1
	BinaryTypeAudio    byte = 4

	MaxNoiseAppPayload = 65535 - 16 - 1 // 65518 bytes per Spec §8.2
)

// SentinelPSK returns the published Sendspin Sentinel PSK (Spec §7.4).
func SentinelPSK() []byte {
	sum := sha256.Sum256([]byte("sendspin-sentinel-psk-v1"))
	return sum[:]
}

// ComputePSKID derives the 43-char base64url psk_id for a given 32-byte PSK (Spec §7.4).
func ComputePSKID(psk []byte) string {
	h := sha256.New()
	h.Write([]byte("sendspin-psk-id-v1"))
	h.Write(psk)
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// HandshakeMsg1Payload is decrypted from Noise message 1 (server -> client).
type HandshakeMsg1Payload struct {
	PSKID       string `json:"psk_id"`
	PSKCategory string `json:"psk_category"` // "lt" | "pr" | "sn"
}

// ResponderHandshake wraps a Sendspin v1 KKpsk2 Noise responder handshake (server = initiator).
type ResponderHandshake struct {
	cs         noise.CipherSuite
	localKey   noise.DHKey
	peerPub    []byte
	prologue   []byte
	pairingPSK []byte
	longTerm   map[string]string // server_id -> base64url(32 bytes)
	serverID   string

	selectedPSK []byte
	selectedCat string
	hs          *noise.HandshakeState
}

func NewResponderHandshake(localPriv, localPub, peerPub, prologue []byte, serverID string, pairingPSK []byte, longTermPSKs map[string]string) (*ResponderHandshake, error) {
	if len(localPriv) != 32 || len(localPub) != 32 || len(peerPub) != 32 {
		return nil, fmt.Errorf("noise keys must be 32 bytes")
	}
	return &ResponderHandshake{
		cs:         noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256),
		localKey:   noise.DHKey{Private: append([]byte(nil), localPriv...), Public: append([]byte(nil), localPub...)},
		peerPub:    append([]byte(nil), peerPub...),
		prologue:   append([]byte(nil), prologue...),
		pairingPSK: append([]byte(nil), pairingPSK...),
		longTerm:   longTermPSKs,
		serverID:   serverID,
	}, nil
}

func (r *ResponderHandshake) newState(psk []byte) (*noise.HandshakeState, error) {
	return noise.NewHandshakeState(noise.Config{
		CipherSuite:           r.cs,
		Pattern:               noise.HandshakeKK,
		Initiator:             false,
		Prologue:              r.prologue,
		PresharedKey:          psk,
		PresharedKeyPlacement: 2, // KKpsk2
		StaticKeypair:         r.localKey,
		PeerStatic:            r.peerPub,
	})
}

func (r *ResponderHandshake) selectPSK(p HandshakeMsg1Payload) ([]byte, string) {
	sentinel := SentinelPSK()
	switch p.PSKCategory {
	case "pr":
		if len(r.pairingPSK) == 32 && ComputePSKID(r.pairingPSK) == p.PSKID {
			return r.pairingPSK, "pr"
		}
	case "lt":
		if b64, ok := r.longTerm[r.serverID]; ok {
			if raw, err := base64.RawURLEncoding.DecodeString(b64); err == nil && len(raw) == 32 {
				if ComputePSKID(raw) == p.PSKID {
					return raw, "lt"
				}
			}
		}
	case "sn":
		return sentinel, "sn"
	}
	// Sentinel fallback (Spec §7.5)
	return sentinel, "sn"
}

// ProcessMessage1 decrypts Noise msg 1, selects the matching PSK (or Sentinel fallback),
// and prepares the handshake state to emit msg 2.
func (r *ResponderHandshake) ProcessMessage1(msg1 []byte) (HandshakeMsg1Payload, error) {
	// Message 1 in KKpsk2 does not mix the PSK yet, so Sentinel decrypts msg1 cleanly.
	tmpHS, err := r.newState(SentinelPSK())
	if err != nil {
		return HandshakeMsg1Payload{}, err
	}
	plain, _, _, err := tmpHS.ReadMessage(nil, msg1)
	if err != nil {
		return HandshakeMsg1Payload{}, fmt.Errorf("read noise msg1: %w", err)
	}
	var payload HandshakeMsg1Payload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return HandshakeMsg1Payload{}, fmt.Errorf("parse noise msg1 payload: %w", err)
	}
	if payload.PSKCategory != "lt" && payload.PSKCategory != "pr" && payload.PSKCategory != "sn" {
		return HandshakeMsg1Payload{}, fmt.Errorf("invalid psk_category %q", payload.PSKCategory)
	}

	psk, cat := r.selectPSK(payload)
	r.selectedPSK = psk
	r.selectedCat = cat

	// Re-run deterministic handshake state with the selected PSK if non-sentinel.
	if cat == "sn" {
		r.hs = tmpHS
	} else {
		hs, err := r.newState(psk)
		if err != nil {
			return HandshakeMsg1Payload{}, err
		}
		if _, _, _, err := hs.ReadMessage(nil, msg1); err != nil {
			return HandshakeMsg1Payload{}, fmt.Errorf("replay noise msg1 with %s psk: %w", cat, err)
		}
		r.hs = hs
	}
	return payload, nil
}

// BuildMessage2 produces Noise msg 2 (with literal payload "{}") and returns transport cipher states.
// Note: for Responder in Noise KK, WriteMessage returns (csRecv, csSend):
// cs1 is initiator->responder (client decrypt), cs2 is responder->initiator (client encrypt).
func (r *ResponderHandshake) BuildMessage2() (msg2 []byte, sendCS, recvCS *noise.CipherState, hash []byte, err error) {
	if r.hs == nil {
		return nil, nil, nil, nil, fmt.Errorf("msg1 not processed")
	}
	msg2, cs1, cs2, err := r.hs.WriteMessage(nil, []byte("{}"))
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("write noise msg2: %w", err)
	}
	h := append([]byte(nil), r.hs.ChannelBinding()...)
	// Initiator encrypts with cs1, Responder encrypts with cs2.
	return msg2, cs2, cs1, h, nil
}

func (r *ResponderHandshake) SelectedCategory() string {
	return r.selectedCat
}

// NoiseSession wraps transport-mode AEAD encryption/decryption and Spec §8.2 fragmentation.
type NoiseSession struct {
	muSend   sync.Mutex
	muRecv   sync.Mutex
	sendCS   *noise.CipherState
	recvCS   *noise.CipherState
	hsHash   []byte
	fragType byte
	fragBuf  []byte
	inFrag   bool
}

func NewNoiseSession(sendCS, recvCS *noise.CipherState, hsHash []byte) *NoiseSession {
	return &NoiseSession{
		sendCS: sendCS,
		recvCS: recvCS,
		hsHash: append([]byte(nil), hsHash...),
	}
}

func (s *NoiseSession) HandshakeHash() []byte {
	s.muRecv.Lock()
	defer s.muRecv.Unlock()
	return append([]byte(nil), s.hsHash...)
}

func (s *NoiseSession) UpdateKeys(sendCS, recvCS *noise.CipherState, hsHash []byte) {
	s.muSend.Lock()
	s.muRecv.Lock()
	s.sendCS = sendCS
	s.recvCS = recvCS
	s.hsHash = append([]byte(nil), hsHash...)
	s.inFrag = false
	s.fragBuf = nil
	s.muRecv.Unlock()
	s.muSend.Unlock()
}

// EncryptFrames splits payload into one or more encrypted Noise transport frames (Spec §8.2).
func (s *NoiseSession) EncryptFrames(msgType byte, payload []byte) ([][]byte, error) {
	s.muSend.Lock()
	defer s.muSend.Unlock()

	if len(payload) <= MaxNoiseAppPayload {
		plain := make([]byte, 1+len(payload))
		plain[0] = msgType
		copy(plain[1:], payload)
		ct, err := s.sendCS.Encrypt(nil, nil, plain)
		if err != nil {
			return nil, err
		}
		return [][]byte{ct}, nil
	}

	var frames [][]byte
	offset := 0
	first := true
	for offset < len(payload) {
		var hdrLen int
		if first {
			hdrLen = 3 // [1][flags][orig_type]
		} else {
			hdrLen = 2 // [1][flags]
		}
		maxChunk := (65535 - 16) - hdrLen
		end := offset + maxChunk
		last := false
		if end >= len(payload) {
			end = len(payload)
			last = true
		}
		var flags byte
		if first {
			flags |= 0x02
		}
		if last {
			flags |= 0x01
		}
		plain := make([]byte, hdrLen+(end-offset))
		plain[0] = BinaryTypeFragment
		plain[1] = flags
		if first {
			plain[2] = msgType
			copy(plain[3:], payload[offset:end])
		} else {
			copy(plain[2:], payload[offset:end])
		}
		ct, err := s.sendCS.Encrypt(nil, nil, plain)
		if err != nil {
			return nil, err
		}
		frames = append(frames, ct)
		offset = end
		first = false
	}
	return frames, nil
}

// DecryptFrame decrypts one Noise transport frame and handles Spec §8.2 reassembly.
// When complete=false, more fragments are needed.
func (s *NoiseSession) DecryptFrame(ciphertext []byte) (msgType byte, payload []byte, complete bool, err error) {
	s.muRecv.Lock()
	defer s.muRecv.Unlock()

	plain, err := s.recvCS.Decrypt(nil, nil, ciphertext)
	if err != nil {
		return 0, nil, false, fmt.Errorf("noise decrypt: %w", err)
	}
	if len(plain) == 0 {
		return 0, nil, false, fmt.Errorf("empty noise plaintext")
	}
	t := plain[0]
	if t == BinaryTypeFragment {
		if len(plain) < 2 {
			return 0, nil, false, fmt.Errorf("fragment missing flags")
		}
		flags := plain[1]
		if flags&0xFC != 0 {
			return 0, nil, false, fmt.Errorf("fragment has reserved flags 0x%02x", flags)
		}
		isFirst := (flags & 0x02) != 0
		isLast := (flags & 0x01) != 0
		if isFirst {
			if s.inFrag {
				return 0, nil, false, fmt.Errorf("nested first fragment")
			}
			if len(plain) < 3 {
				return 0, nil, false, fmt.Errorf("first fragment missing orig_type")
			}
			orig := plain[2]
			if orig == BinaryTypeFragment {
				return 0, nil, false, fmt.Errorf("fragment orig_type cannot be 1")
			}
			s.inFrag = true
			s.fragType = orig
			s.fragBuf = append(s.fragBuf[:0], plain[3:]...)
		} else {
			if !s.inFrag {
				return 0, nil, false, fmt.Errorf("unexpected continuation fragment")
			}
			s.fragBuf = append(s.fragBuf, plain[2:]...)
		}
		if len(s.fragBuf) > 16*1024*1024 {
			return 0, nil, false, fmt.Errorf("fragmented message exceeds 16MB")
		}
		if isLast {
			outType := s.fragType
			out := make([]byte, len(s.fragBuf))
			copy(out, s.fragBuf)
			s.inFrag = false
			s.fragBuf = nil
			return outType, out, true, nil
		}
		return 0, nil, false, nil
	}
	if s.inFrag {
		return 0, nil, false, fmt.Errorf("non-fragment message during active fragment sequence")
	}
	return t, plain[1:], true, nil
}
