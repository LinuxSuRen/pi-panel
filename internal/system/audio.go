package system

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Audio describes whether the host exposes audio playback and capture devices.
// The board itself only has an output jack and HDMI; recording requires an
// external USB or I2S microphone.
type Audio struct {
	Output BusStatus `json:"output"`
	Input  BusStatus `json:"input"`
	Cards  []string  `json:"cards,omitempty"`
}

type audioPaths struct {
	procCards string
	procPCM   string
	dev       string
	drm       string
	config    string
}

type pcmStream struct {
	label    string
	playback bool
	capture  bool
}

// DetectAudio inspects ALSA device nodes and procfs. It is read-only and never
// changes the audio configuration.
func DetectAudio() Audio {
	return readAudio(audioPaths{
		procCards: "/proc/asound/cards",
		procPCM:   "/proc/asound/pcm",
		dev:       "/dev/snd",
		drm:       "/sys/class/drm",
		config:    firstExisting("/boot/firmware/config.txt", "/boot/config.txt"),
	})
}

func readAudio(paths audioPaths) Audio {
	cards := parseAudioCards(readFile(paths.procCards))
	streams := parsePCMStreams(readFile(paths.procPCM))
	if len(streams) == 0 {
		streams = scanSndDevices(paths.dev)
	}

	var playback, capture []string
	for _, stream := range streams {
		if stream.playback {
			playback = append(playback, stream.label)
		}
		if stream.capture {
			capture = append(capture, stream.label)
		}
	}

	configLines := activeConfigLines(readFile(paths.config))
	audioDisabled := anyLine(configLines, func(line string) bool {
		return strings.Contains(strings.ToLower(line), "dtparam=audio=off")
	})

	audio := Audio{
		Output: BusStatus{Enabled: len(playback) > 0, Devices: playback},
		Input:  BusStatus{Enabled: len(capture) > 0, Devices: capture},
		Cards:  cards,
	}

	var outputNotes []string
	if len(cards) == 0 && len(streams) == 0 {
		outputNotes = append(outputNotes, "未检测到声卡；精简系统可能没有启用 ALSA，或板载音频已在启动配置中关闭")
	} else if len(playback) == 0 {
		outputNotes = append(outputNotes, "检测到声卡，但没有可用的播放 PCM 设备")
	}
	if hasSoundCard(cards, "headphone", "analog", "bcm2835") {
		outputNotes = append(outputNotes, "板载 3.5mm 模拟输出可用；耳机是否插入取决于系统是否提供插孔检测")
	}
	if hasSoundCard(cards, "usb") {
		outputNotes = append(outputNotes, "检测到 USB 音频设备")
	}
	if displays := connectedHDMI(paths.drm); len(displays) > 0 {
		outputNotes = append(outputNotes, "HDMI 已连接："+strings.Join(displays, "、")+"；显示器带扬声器时可经 HDMI 输出声音")
	}
	if audioDisabled {
		outputNotes = append(outputNotes, "启动配置已关闭板载音频（dtparam=audio=off）")
	}
	audio.Output.Note = strings.Join(outputNotes, "；")

	var inputNotes []string
	if !audio.Input.Enabled {
		if len(cards) == 0 && len(streams) == 0 {
			inputNotes = append(inputNotes, "未检测到声卡，也没有可用的录音设备")
		}
		inputNotes = append(inputNotes, "树莓派没有内置麦克风；录音需要外接 USB 麦克风或 I2S 麦克风")
	} else if hasSoundCard(cards, "usb") {
		inputNotes = append(inputNotes, "检测到 USB 音频设备，可能支持录音")
	}
	if audioDisabled {
		inputNotes = append(inputNotes, "启动配置已关闭板载音频（dtparam=audio=off）")
	}
	audio.Input.Note = strings.Join(inputNotes, "；")

	return audio
}

var cardLinePattern = regexp.MustCompile(`^\s*(\d+)\s+\[([^\]]*)\]\s*:\s*(.*)$`)

// parseAudioCards extracts a readable list from /proc/asound/cards:
//
//	0 [Headphones     ]: bcm2835_headpho - bcm2835 Headphones
//	                     bcm2835 Headphones
func parseAudioCards(raw string) []string {
	var cards []string
	for _, line := range strings.Split(raw, "\n") {
		matches := cardLinePattern.FindStringSubmatch(line)
		if matches == nil {
			continue
		}
		label := fmt.Sprintf("card %s [%s]", matches[1], strings.TrimSpace(matches[2]))
		if desc := strings.TrimSpace(matches[3]); desc != "" {
			label += " " + desc
		}
		cards = append(cards, label)
	}
	return cards
}

// parsePCMStreams extracts playback/capture streams from /proc/asound/pcm:
//
//	00-00: Headphones pcm - : playback 1
//	01-00: USB Audio : USB Audio : playback 1 : capture 1
func parsePCMStreams(raw string) []pcmStream {
	var streams []pcmStream
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		id, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		parts := strings.Split(rest, ":")
		name := strings.TrimSuffix(strings.TrimSpace(parts[0]), " -")
		label := strings.TrimSpace(id)
		if name != "" {
			label += " " + name
		}
		value := strings.ToLower(rest)
		streams = append(streams, pcmStream{
			label:    label,
			playback: strings.Contains(value, "playback"),
			capture:  strings.Contains(value, "capture"),
		})
	}
	return streams
}

// scanSndDevices falls back to /dev/snd when procfs is not mounted. Playback
// PCM nodes end in "p" and capture nodes in "c".
func scanSndDevices(dir string) []pcmStream {
	var streams []pcmStream
	if dir == "" {
		return streams
	}
	for _, pattern := range []string{"pcmC*D*p", "pcmC*D*c"} {
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			continue
		}
		for _, path := range matches {
			name := filepath.Base(path)
			streams = append(streams, pcmStream{
				label:    name,
				playback: strings.HasSuffix(name, "p"),
				capture:  strings.HasSuffix(name, "c"),
			})
		}
	}
	sort.Slice(streams, func(i, j int) bool { return streams[i].label < streams[j].label })
	return streams
}

func hasSoundCard(cards []string, terms ...string) bool {
	for _, card := range cards {
		value := strings.ToLower(card)
		for _, term := range terms {
			if strings.Contains(value, term) {
				return true
			}
		}
	}
	return false
}

// connectedHDMI returns the HDMI connectors that currently report a connected
// display, for example "card1-HDMI-A-1".
func connectedHDMI(root string) []string {
	if root == "" {
		return nil
	}
	matches, err := filepath.Glob(filepath.Join(root, "card*-HDMI*/status"))
	if err != nil {
		return nil
	}
	var connected []string
	for _, path := range matches {
		if strings.TrimSpace(readFile(path)) != "connected" {
			continue
		}
		connected = append(connected, filepath.Base(filepath.Dir(path)))
	}
	sort.Strings(connected)
	return connected
}
