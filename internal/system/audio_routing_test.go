package system

import (
	"reflect"
	"testing"
)

func TestParsePactlDevices(t *testing.T) {
	raw := "0\talsa_output.platform-headphones.analog-stereo\tmodule-alsa-card.c\tstereo-float32le 2ch 44100Hz\tSUSPENDED\n" +
		"1\tbluez_output.C0_DA_5E_89_EB_43.a2dp-sink\tmodule-bluez5-device.c\tstereo-float32le 2ch 44100Hz\tRUNNING\n"
	want := []AudioDevice{
		{Name: "alsa_output.platform-headphones.analog-stereo", Description: "alsa_output.platform-headphones.analog-stereo"},
		{Name: "bluez_output.C0_DA_5E_89_EB_43.a2dp-sink", Description: "bluez_output.C0_DA_5E_89_EB_43.a2dp-sink"},
	}
	if got := parsePactlDevices(raw, false); !reflect.DeepEqual(got, want) {
		t.Fatalf("outputs = %#v, want %#v", got, want)
	}
}

func TestParsePactlSourcesExcludesMonitorsAndDuplicates(t *testing.T) {
	raw := "0\talsa_input.usb-microphone.analog-stereo\tmodule-alsa-card.c\tmono-float32le 1ch 44100Hz\tSUSPENDED\n" +
		"1\tbluez_output.C0_DA_5E_89_EB_43.a2dp-sink.monitor\tmodule-bluez5-device.c\tstereo-float32le 2ch 44100Hz\tSUSPENDED\n" +
		"2\talsa_input.usb-microphone.analog-stereo\tmodule-alsa-card.c\tmono-float32le 1ch 44100Hz\tSUSPENDED\n"
	want := []AudioDevice{{Name: "alsa_input.usb-microphone.analog-stereo", Description: "alsa_input.usb-microphone.analog-stereo"}}
	if got := parsePactlDevices(raw, true); !reflect.DeepEqual(got, want) {
		t.Fatalf("sources = %#v, want %#v", got, want)
	}
}

func TestAudioDeviceExistsRequiresExactName(t *testing.T) {
	devices := []AudioDevice{{Name: "bluez_output.device"}}
	if !audioDeviceExists(devices, "bluez_output.device") || audioDeviceExists(devices, "bluez_output") {
		t.Fatal("audio device lookup should use exact names")
	}
}

func TestAddPactlDescriptions(t *testing.T) {
	devices := []AudioDevice{
		{Name: "bluez_output.C0_DA_5E_89_EB_43.1", Description: "bluez_output.C0_DA_5E_89_EB_43.1"},
		{Name: "alsa_output.test", Description: "alsa_output.test"},
	}
	raw := "Sink #0\n\tName: bluez_output.C0_DA_5E_89_EB_43.1\n\tDescription: HUAWEI FreeClip 2\n"
	got := addPactlDescriptions(devices, raw)
	if got[0].Description != "HUAWEI FreeClip 2" || got[1].Description != "alsa_output.test" {
		t.Fatalf("descriptions = %#v", got)
	}
}

func TestParsePactlCards(t *testing.T) {
	raw := `Card #2
	Name: bluez_card.C0_DA_5E_89_EB_43
	Description: HUAWEI FreeClip 2
	Profiles:
		a2dp-sink: High Fidelity Playback (A2DP Sink) (sinks: 1, sources: 0, available: yes)
		headset-head-unit: Headset Head Unit (HSP/HFP) (sinks: 1, sources: 1, available: yes)
		off: Off (available: yes)
		unavailable-profile: Unavailable (sinks: 0, sources: 0, available: no)
	Active Profile: a2dp-sink
`
	cards := parsePactlCards(raw)
	if len(cards) != 1 || cards[0].Name != "bluez_card.C0_DA_5E_89_EB_43" ||
		cards[0].Description != "HUAWEI FreeClip 2" || cards[0].ActiveProfile != "a2dp-sink" ||
		len(cards[0].Profiles) != 4 || !audioProfileExists(cards, cards[0].Name, "headset-head-unit") ||
		audioProfileExists(cards, cards[0].Name, "unavailable-profile") {
		t.Fatalf("cards = %#v", cards)
	}
}
