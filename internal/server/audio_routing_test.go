package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/LinuxSuRen/pi-panel/internal/system"
)

type fakeAudioRouter struct {
	routing   system.AudioRouting
	listErr   error
	setErr    error
	direction string
	device    string
	card      string
	profile   string
}

func (f *fakeAudioRouter) List(context.Context) (system.AudioRouting, error) {
	return f.routing, f.listErr
}

func (f *fakeAudioRouter) SetDefault(_ context.Context, direction, device string) error {
	f.direction, f.device = direction, device
	return f.setErr
}

func (f *fakeAudioRouter) SetProfile(_ context.Context, card, profile string) error {
	f.card, f.profile = card, profile
	return f.setErr
}

func TestAudioRoutingHandlers(t *testing.T) {
	router := &fakeAudioRouter{
		routing: system.AudioRouting{
			Available: true,
			Outputs:   []system.AudioDevice{{Name: "bluez_output", Description: "FreeClip 2"}},
		},
	}
	s := &Server{cfg: Config{AudioRouter: router}}
	recorder := httptest.NewRecorder()
	s.handleAudioRouting(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "FreeClip 2") {
		t.Fatalf("routing = %d %s", recorder.Code, recorder.Body)
	}

	recorder = httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"direction":"output","device":"bluez_output"}`))
	s.handleSetAudioRoute(recorder, request)
	if recorder.Code != http.StatusNoContent || router.direction != "output" || router.device != "bluez_output" {
		t.Fatalf("set route = %d %s, selected %q/%q", recorder.Code, recorder.Body, router.direction, router.device)
	}

	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"card":"bluez_card.freeclip","profile":"headset-head-unit"}`))
	s.handleSetAudioProfile(recorder, request)
	if recorder.Code != http.StatusNoContent || router.card != "bluez_card.freeclip" || router.profile != "headset-head-unit" {
		t.Fatalf("set profile = %d %s, selected %q/%q", recorder.Code, recorder.Body, router.card, router.profile)
	}
}

func TestAudioRoutingErrorsAreNotHidden(t *testing.T) {
	s := &Server{cfg: Config{AudioRouter: &fakeAudioRouter{listErr: errors.New("audio bus down")}}}
	recorder := httptest.NewRecorder()
	s.handleAudioRouting(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusServiceUnavailable || !strings.Contains(recorder.Body.String(), "audio_unavailable") {
		t.Fatalf("routing error = %d %s", recorder.Code, recorder.Body)
	}

	recorder = httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"direction":"invalid","device":"sink"}`))
	s.handleSetAudioRoute(recorder, request)
	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "audio_invalid") {
		t.Fatalf("invalid direction = %d %s", recorder.Code, recorder.Body)
	}
}
