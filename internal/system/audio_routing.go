package system

import (
	"context"
	"errors"
	"strings"
)

var (
	ErrAudioRoutingUnavailable = errors.New("音频路由不可用")
	ErrAudioDeviceNotFound     = errors.New("音频设备不存在")
	ErrAudioDirectionInvalid   = errors.New("音频方向无效")
	ErrAudioCardNotFound       = errors.New("音频卡不存在")
	ErrAudioProfileNotFound    = errors.New("音频配置不存在")
)

type AudioDevice struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type AudioRouting struct {
	Available     bool          `json:"available"`
	Backend       string        `json:"backend,omitempty"`
	Note          string        `json:"note,omitempty"`
	Outputs       []AudioDevice `json:"outputs"`
	Inputs        []AudioDevice `json:"inputs"`
	Cards         []AudioCard   `json:"cards"`
	DefaultOutput string        `json:"default_output,omitempty"`
	DefaultInput  string        `json:"default_input,omitempty"`
}

type AudioCard struct {
	Name          string         `json:"name"`
	Description   string         `json:"description"`
	ActiveProfile string         `json:"active_profile"`
	Profiles      []AudioProfile `json:"profiles"`
}

type AudioProfile struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Available   bool   `json:"available"`
}

type AudioRouter interface {
	List(context.Context) (AudioRouting, error)
	SetDefault(context.Context, string, string) error
	SetProfile(context.Context, string, string) error
}

func NewAudioRouter() AudioRouter {
	return newAudioRouter()
}

func parsePactlDevices(raw string, excludeMonitors bool) []AudioDevice {
	var devices []AudioDevice
	seen := make(map[string]struct{})
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimSpace(fields[1])
		if name == "" || (excludeMonitors && strings.HasSuffix(name, ".monitor")) {
			continue
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		devices = append(devices, AudioDevice{Name: name, Description: name})
	}
	return devices
}

func addPactlDescriptions(devices []AudioDevice, raw string) []AudioDevice {
	descriptions := make(map[string]string)
	name := ""
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "Sink #"), strings.HasPrefix(line, "Source #"):
			name = ""
		case strings.HasPrefix(line, "Name: "):
			name = strings.TrimSpace(strings.TrimPrefix(line, "Name: "))
		case strings.HasPrefix(line, "Description: ") && name != "":
			descriptions[name] = strings.TrimSpace(strings.TrimPrefix(line, "Description: "))
		}
	}
	for i := range devices {
		if description := descriptions[devices[i].Name]; description != "" {
			devices[i].Description = description
		}
	}
	return devices
}

func parsePactlCards(raw string) []AudioCard {
	var cards []AudioCard
	var current *AudioCard
	inProfiles := false
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if strings.HasPrefix(trimmed, "Card #") {
			if current != nil {
				cards = append(cards, *current)
			}
			current = &AudioCard{}
			inProfiles = false
			continue
		}
		if current == nil || trimmed == "" {
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "Name: "):
			current.Name = strings.TrimSpace(strings.TrimPrefix(trimmed, "Name: "))
			inProfiles = false
		case strings.HasPrefix(trimmed, "Description: "):
			current.Description = strings.TrimSpace(strings.TrimPrefix(trimmed, "Description: "))
			inProfiles = false
		case strings.HasPrefix(trimmed, "Active Profile: "):
			current.ActiveProfile = strings.TrimSpace(strings.TrimPrefix(trimmed, "Active Profile: "))
			inProfiles = false
		case trimmed == "Profiles:":
			inProfiles = true
		case inProfiles && indent > 0:
			separator := strings.Index(trimmed, ": ")
			if separator < 1 {
				continue
			}
			profileLine := trimmed[separator+2:]
			available := !strings.Contains(profileLine, "available: no")
			if details := strings.Index(profileLine, " (sinks:"); details >= 0 {
				profileLine = profileLine[:details]
			}
			current.Profiles = append(current.Profiles, AudioProfile{
				Name:        strings.TrimSpace(trimmed[:separator]),
				Description: strings.TrimSpace(profileLine),
				Available:   available,
			})
		case indent < 4:
			inProfiles = false
		}
	}
	if current != nil {
		cards = append(cards, *current)
	}
	return cards
}

func audioProfileExists(cards []AudioCard, cardName, profileName string) bool {
	for _, card := range cards {
		if card.Name != cardName {
			continue
		}
		for _, profile := range card.Profiles {
			if profile.Name == profileName && profile.Available {
				return true
			}
		}
		return false
	}
	return false
}

func audioDeviceExists(devices []AudioDevice, name string) bool {
	for _, device := range devices {
		if device.Name == name {
			return true
		}
	}
	return false
}
