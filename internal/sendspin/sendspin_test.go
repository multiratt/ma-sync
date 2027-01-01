package sendspin

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/flynn/noise"
	"github.com/gorilla/websocket"
)

func genKeypair(t *testing.T) (priv, pub []byte, b64 string) {
	t.Helper()
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k.Bytes(), k.PublicKey().Bytes(), base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes())
}

func TestNoiseKKpsk2AndFragmentation(t *testing.T) {
	cPriv, cPub, _ := genKeypair(t)
	sPriv, sPub, sID := genKeypair(t)
	prologue := []byte(`{"type":"client/init"}{"type":"server/init"}`)
	cs := noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256)
	psk := SentinelPSK()

	initHS, err := noise.NewHandshakeState(noise.Config{
		CipherSuite:           cs,
		Pattern:               noise.HandshakeKK,
		Initiator:             true,
		Prologue:              prologue,
		PresharedKey:          psk,
		PresharedKeyPlacement: 2,
		StaticKeypair:         noise.DHKey{Private: sPriv, Public: sPub},
		PeerStatic:            cPub,
	})
	if err != nil {
		t.Fatal(err)
	}
	p1, _ := json.Marshal(HandshakeMsg1Payload{PSKID: ComputePSKID(psk), PSKCategory: "sn"})
	msg1, _, _, err := initHS.WriteMessage(nil, p1)
	if err != nil {
		t.Fatal(err)
	}

	rh, err := NewResponderHandshake(cPriv, cPub, sPub, prologue, sID, psk, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rh.ProcessMessage1(msg1); err != nil {
		t.Fatal(err)
	}
	msg2, cSend, cRecv, cHash, err := rh.BuildMessage2()
	if err != nil {
		t.Fatal(err)
	}

	plain2, iSend, iRecv, err := initHS.ReadMessage(nil, msg2)
	if err != nil {
		t.Fatal(err)
	}
	if string(plain2) != "{}" {
		t.Fatalf("expected {}, got %q", plain2)
	}

	srvSess := NewNoiseSession(iSend, iRecv, initHS.ChannelBinding())
	cliSess := NewNoiseSession(cSend, cRecv, cHash)

	// Test fragmented 150 KB payload round-trip.
	big := make([]byte, 150000)
	for i := range big {
		big[i] = byte(i % 251)
	}
	frames, err := srvSess.EncryptFrames(BinaryTypeAudio, big)
	if err != nil {
		t.Fatal(err)
	}
	if len(frames) < 3 {
		t.Fatalf("expected >=3 fragments, got %d", len(frames))
	}
	var gotType byte
	var got []byte
	for i, f := range frames {
		mt, data, done, err := cliSess.DecryptFrame(f)
		if err != nil {
			t.Fatalf("frame %d decrypt failed: %v", i, err)
		}
		if i < len(frames)-1 && done {
			t.Fatalf("unexpected early completion at frame %d", i)
		}
		if done {
			gotType = mt
			got = data
		}
	}
	if gotType != BinaryTypeAudio || len(got) != len(big) {
		t.Fatalf("reassembly mismatch: type=%d len=%d", gotType, len(got))
	}
}

func TestTimeFilter(t *testing.T) {
	tf := NewTimeFilter()
	// Simulated server clock is +500_000 us ahead of client, RTT = 20_000 us.
	for i := int64(1); i <= 5; i++ {
		t1 := i * 1_000_000
		t2 := t1 + 510_000
		t3 := t2 + 100
		t4 := t1 + 20_100
		tf.Update(t1, t2, t3, t4)
	}
	if tf.Count() != 5 {
		t.Fatalf("expected 5 samples, got %d", tf.Count())
	}
	gotClient := tf.ComputeClientTime(10_500_000)
	if gotClient < 9_990_000 || gotClient > 10_010_000 {
		t.Fatalf("unexpected client time: %d", gotClient)
	}
}

func TestEncryptedSendspinClientEndToEnd(t *testing.T) {
	cPriv, cPub, cID := genKeypair(t)
	sPriv, sPub, sID := genKeypair(t)
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}

	chunkCh := make(chan AudioChunk, 1)
	metaCh := make(chan Metadata, 1)
	connCh := make(chan bool, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sendspin" {
			http.NotFound(w, r)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		// Proxy auth
		var auth map[string]any
		if err := conn.ReadJSON(&auth); err != nil {
			return
		}
		_ = conn.WriteJSON(map[string]any{"type": "auth_ok"})

		// client/init
		_, rawCI, err := conn.ReadMessage()
		if err != nil {
			return
		}
		rawSI, _ := json.Marshal(map[string]any{
			"type":    "server/init",
			"payload": map[string]any{"server_id": sID, "version": 1},
		})
		_ = conn.WriteMessage(websocket.TextMessage, rawSI)

		prologue := append(append([]byte(nil), rawCI...), rawSI...)
		cs := noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256)
		psk := SentinelPSK()
		ihs, err := noise.NewHandshakeState(noise.Config{
			CipherSuite:           cs,
			Pattern:               noise.HandshakeKK,
			Initiator:             true,
			Prologue:              prologue,
			PresharedKey:          psk,
			PresharedKeyPlacement: 2,
			StaticKeypair:         noise.DHKey{Private: sPriv, Public: sPub},
			PeerStatic:            cPub,
		})
		if err != nil {
			return
		}
		p1, _ := json.Marshal(HandshakeMsg1Payload{PSKID: ComputePSKID(psk), PSKCategory: "sn"})
		m1, _, _, err := ihs.WriteMessage(nil, p1)
		if err != nil {
			return
		}
		_ = conn.WriteJSON(map[string]any{"type": "noise/handshake", "payload": map[string]any{"data": base64.RawURLEncoding.EncodeToString(m1)}})

		var m2Env struct {
			Payload struct {
				Data string `json:"data"`
			} `json:"payload"`
		}
		if err := conn.ReadJSON(&m2Env); err != nil {
			return
		}
		m2, _ := base64.RawURLEncoding.DecodeString(m2Env.Payload.Data)
		_, iSend, iRecv, err := ihs.ReadMessage(nil, m2)
		if err != nil {
			return
		}
		sess := NewNoiseSession(iSend, iRecv, ihs.ChannelBinding())

		sendEnc := func(mt byte, payload []byte) {
			frames, _ := sess.EncryptFrames(mt, payload)
			for _, f := range frames {
				_ = conn.WriteMessage(websocket.BinaryMessage, f)
			}
		}
		sendEncJSON := func(t string, p any) {
			b, _ := json.Marshal(map[string]any{"type": t, "payload": p})
			sendEnc(BinaryTypeJSON, b)
		}

		sendEncJSON("server/hello", map[string]any{"name": "Test MA"})
		// Wait client/hello
		mt, rawHello, herr := conn.ReadMessage()
		if herr != nil {
			t.Logf("mock server read client/hello err: %v", herr)
			return
		}
		if _, _, _, derr := sess.DecryptFrame(rawHello); derr != nil {
			t.Logf("mock server decrypt client/hello (mt=%d) err: %v", mt, derr)
			return
		}
		sendEncJSON("server/activate", map[string]any{"activities": []string{"playback"}, "active_roles": []string{"player@v1", "metadata@v1"}})

		// Answer time messages and send stream/start + metadata + audio chunk
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				t.Logf("mock server readloop err: %v", err)
				return
			}
			bt, data, done, err := sess.DecryptFrame(raw)
			if err != nil || !done || bt != BinaryTypeJSON {
				t.Logf("mock server decrypt err=%v done=%v bt=%d", err, done, bt)
				continue
			}
			var msg struct {
				Type    string `json:"type"`
				Payload struct {
					ClientTransmitted int64 `json:"client_transmitted"`
				} `json:"payload"`
			}
			_ = json.Unmarshal(data, &msg)
			switch msg.Type {
			case "client/time":
				sendEncJSON("server/time", map[string]any{
					"client_transmitted": msg.Payload.ClientTransmitted,
					"server_received":    msg.Payload.ClientTransmitted + 10,
					"server_transmitted": msg.Payload.ClientTransmitted + 20,
				})
			case "client/state":
				sendEncJSON("server/state", map[string]any{"metadata": map[string]any{"title": "เพลงทดสอบ", "artist": "Art"}})
				sendEncJSON("stream/start", map[string]any{"server_transmitted": 1, "player": map[string]any{"codec": "opus", "sample_rate": 48000, "channels": 2, "bit_depth": 16}})
				chunk := make([]byte, 12+4)
				binary.BigEndian.PutUint64(chunk[0:8], 123456)
				binary.BigEndian.PutUint32(chunk[8:12], 50000)
				copy(chunk[12:], []byte("OPUS"))
				sendEnc(BinaryTypeAudio, chunk)
				time.Sleep(150 * time.Millisecond)
				return
			}
		}
	}))
	defer srv.Close()

	cli := NewClient(Config{
		ServerURL:    srv.URL,
		Token:        "tok",
		ClientID:     cID,
		IdentityPriv: cPriv,
		IdentityPub:  cPub,
		PairingPSK:   SentinelPSK(),
		Name:         "RG35XX SP",
		Quality:      "opus_high",
		Volume:       80,
		Callbacks: Callbacks{
			OnConnected:  func(enc bool, _ string) { connCh <- enc },
			OnAudioChunk: func(ch AudioChunk) { chunkCh <- ch },
			OnMetadata:   func(m Metadata) { metaCh <- m },
		},
	})
	defer cli.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := cli.Connect(ctx); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	select {
	case enc := <-connCh:
		if !enc {
			t.Fatal("expected encrypted v1 connection")
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for OnConnected")
	}
	select {
	case m := <-metaCh:
		if m.Title != "เพลงทดสอบ" {
			t.Fatalf("unexpected metadata title: %q", m.Title)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for OnMetadata")
	}
	select {
	case ch := <-chunkCh:
		if ch.TimestampUS != 123456 || ch.SendAheadUS != 50000 || string(ch.Data) != "OPUS" {
			t.Fatalf("unexpected chunk: %+v", ch)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for OnAudioChunk")
	}
}

func TestLegacyFallbackUnencrypted(t *testing.T) {
	_, _, cID := genKeypair(t)
	cPriv, cPub, _ := genKeypair(t)
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	chunkCh := make(chan AudioChunk, 1)
	attempt := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt++
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var auth map[string]any
		_ = conn.ReadJSON(&auth)
		_ = conn.WriteJSON(map[string]any{"type": "auth_ok"})
		_, first, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if strings.Contains(string(first), "client/init") {
			// Reject v1 to trigger legacy fallback
			_ = conn.WriteJSON(map[string]any{"type": "server/error", "payload": map[string]any{"reason": "unsupported_version"}})
			return
		}
		_ = conn.WriteJSON(map[string]any{"type": "stream/start", "payload": map[string]any{"player": map[string]any{"codec": "pcm", "sample_rate": 48000, "channels": 2, "bit_depth": 16}}})
		msg := make([]byte, 1+8+4)
		msg[0] = BinaryTypeAudio
		binary.BigEndian.PutUint64(msg[1:9], 777)
		copy(msg[9:], []byte("PCMD"))
		_ = conn.WriteMessage(websocket.BinaryMessage, msg)
		time.Sleep(100 * time.Millisecond)
	}))
	defer srv.Close()

	cli := NewClient(Config{
		ServerURL:    srv.URL,
		Token:        "tok",
		ClientID:     cID,
		IdentityPriv: cPriv,
		IdentityPub:  cPub,
		Callbacks: Callbacks{
			OnAudioChunk: func(ch AudioChunk) { chunkCh <- ch },
		},
	})
	defer cli.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := cli.Connect(ctx); err != nil {
		t.Fatalf("Connect legacy failed: %v", err)
	}
	select {
	case ch := <-chunkCh:
		if ch.TimestampUS != 777 || string(ch.Data) != "PCMD" {
			t.Fatalf("unexpected legacy chunk: %+v", ch)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for legacy chunk")
	}
}

func TestBufferCapacityForQuality(t *testing.T) {
	if got := bufferCapacityForQuality("opus_low"); got != 65536 {
		t.Fatalf("expected opus_low buffer_capacity=65536, got %d", got)
	}
	if got := bufferCapacityForQuality("opus_high"); got != 131072 {
		t.Fatalf("expected opus_high buffer_capacity=131072, got %d", got)
	}
	if got := bufferCapacityForQuality("flac"); got != 524288 {
		t.Fatalf("expected flac buffer_capacity=524288, got %d", got)
	}
}
