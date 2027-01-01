package sdl2

import (
	"testing"
	"unsafe"
)

func TestAudioSpecSize(t *testing.T) {
	if got := unsafe.Sizeof(AudioSpec{}); got != 32 {
		t.Fatalf("expected 32-byte AudioSpec struct for 64-bit Linux ABI, got %d", got)
	}
}

func TestComputeLogicalSize(t *testing.T) {
	w, h := ComputeLogicalSize(640, 480)
	if w != 640 || h != 480 {
		t.Fatalf("expected 640x480, got %dx%d", w, h)
	}
	w, h = ComputeLogicalSize(720, 720)
	if w != 540 || h != 540 {
		t.Fatalf("expected 540x540, got %dx%d", w, h)
	}
	w, h = ComputeLogicalSize(1280, 720)
	if w != 853 || h != 480 {
		if w != 854 {
			t.Fatalf("expected 853/854x480, got %dx%d", w, h)
		}
	}
}

func TestAudioQueueDummyDriver(t *testing.T) {
	lib, err := Load()
	if err != nil {
		t.Skipf("libSDL2 not available: %v", err)
	}
	if err := lib.InitSubSystem(INIT_AUDIO); err != nil {
		t.Fatalf("InitSubSystem(INIT_AUDIO): %v", err)
	}
	defer lib.Quit()

	dev, spec, err := lib.OpenAudioDevice(48000, 2, 1024)
	if err != nil {
		t.Fatalf("OpenAudioDevice: %v", err)
	}
	defer lib.CloseAudioDevice(dev)
	if spec.Freq != 48000 || spec.Channels != 2 {
		t.Fatalf("unexpected obtained spec: %+v", spec)
	}
	pcm := make([]byte, 4800*4) // 100ms stereo S16LE
	if err := lib.QueueAudio(dev, pcm); err != nil {
		t.Fatalf("QueueAudio: %v", err)
	}
	if sz := lib.GetQueuedAudioSize(dev); sz == 0 {
		t.Fatal("expected queued audio size > 0")
	}
	lib.PauseAudioDevice(dev, false)
	lib.ClearQueuedAudio(dev)
	if sz := lib.GetQueuedAudioSize(dev); sz != 0 {
		t.Fatalf("expected 0 after clear, got %d", sz)
	}
}
