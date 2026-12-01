package system

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeAudioFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func audioFixture(t *testing.T) audioPaths {
	t.Helper()
	root := t.TempDir()
	return audioPaths{
		procCards: filepath.Join(root, "proc/asound/cards"),
		procPCM:   filepath.Join(root, "proc/asound/pcm"),
		dev:       filepath.Join(root, "dev/snd"),
		drm:       filepath.Join(root, "sys/class/drm"),
		config:    filepath.Join(root, "boot/firmware/config.txt"),
	}
}

func TestReadAudioOutputWithHDMI(t *testing.T) {
	paths := audioFixture(t)
	writeAudioFile(t, paths.procCards, strings.Join([]string{
		" 0 [Headphones     ]: bcm2835_headpho - bcm2835 Headphones",
		"                      bcm2835 Headphones",
		" 1 [vc4hdmi        ]: vc4-hdmi - vc4-hdmi",
		"                      vc4-hdmi",
	}, "\n"))
	writeAudioFile(t, paths.procPCM, "00-00: Headphones pcm - : playback 1\n01-00: MAI PCM i2s-hifi-0 : playback 1\n")
	writeAudioFile(t, paths.config, "#dtparam=audio=off\ndtparam=audio=on\n")
	writeAudioFile(t, filepath.Join(paths.drm, "card1-HDMI-A-1/status"), "connected\n")
	writeAudioFile(t, filepath.Join(paths.drm, "card1-HDMI-A-2/status"), "disconnected\n")

	audio := readAudio(paths)
	if !audio.Output.Enabled || len(audio.Output.Devices) != 2 {
		t.Fatalf("output = %+v", audio.Output)
	}
	if audio.Input.Enabled {
		t.Fatalf("input should be unavailable: %+v", audio.Input)
	}
	if len(audio.Cards) != 2 {
		t.Fatalf("cards = %+v", audio.Cards)
	}
	for _, want := range []string{"HDMI", "3.5mm", "card1-HDMI-A-1"} {
		if !strings.Contains(audio.Output.Note, want) {
			t.Fatalf("output note %q is missing %q", audio.Output.Note, want)
		}
	}
	if strings.Contains(audio.Output.Note, "已关闭") {
		t.Fatalf("commented audio=off should be ignored: %q", audio.Output.Note)
	}
}

func TestReadAudioUSBCapture(t *testing.T) {
	paths := audioFixture(t)
	writeAudioFile(t, paths.procCards, " 2 [Device         ]: USB-Audio - USB Audio Device\n")
	writeAudioFile(t, paths.procPCM, "02-00: USB Audio : USB Audio : playback 1 : capture 1\n")

	audio := readAudio(paths)
	if !audio.Output.Enabled || !audio.Input.Enabled {
		t.Fatalf("audio = %+v", audio)
	}
	if !strings.Contains(audio.Output.Note, "USB") {
		t.Fatalf("output note = %q", audio.Output.Note)
	}
	if !strings.Contains(audio.Input.Note, "USB") {
		t.Fatalf("input note = %q", audio.Input.Note)
	}
}

func TestReadAudioUnavailable(t *testing.T) {
	paths := audioFixture(t)
	writeAudioFile(t, paths.config, "dtparam=audio=off\n")

	audio := readAudio(paths)
	if audio.Output.Enabled || audio.Input.Enabled {
		t.Fatalf("audio should be unavailable: %+v", audio)
	}
	for _, want := range []string{"未检测到声卡", "dtparam=audio=off"} {
		if !strings.Contains(audio.Output.Note, want) {
			t.Fatalf("output note %q is missing %q", audio.Output.Note, want)
		}
	}
	if !strings.Contains(audio.Input.Note, "没有内置麦克风") {
		t.Fatalf("input note = %q", audio.Input.Note)
	}
}

func TestReadAudioDevNodeFallback(t *testing.T) {
	paths := audioFixture(t)
	writeAudioFile(t, filepath.Join(paths.dev, "pcmC0D0p"), "")
	writeAudioFile(t, filepath.Join(paths.dev, "pcmC0D0c"), "")

	audio := readAudio(paths)
	if !audio.Output.Enabled || len(audio.Output.Devices) != 1 || audio.Output.Devices[0] != "pcmC0D0p" {
		t.Fatalf("output = %+v", audio.Output)
	}
	if !audio.Input.Enabled || len(audio.Input.Devices) != 1 || audio.Input.Devices[0] != "pcmC0D0c" {
		t.Fatalf("input = %+v", audio.Input)
	}
}
