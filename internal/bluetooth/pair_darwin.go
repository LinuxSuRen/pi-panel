//go:build darwin && cgo

package bluetooth

/*
#cgo LDFLAGS: -framework Foundation -framework IOBluetooth
#include <stdint.h>
#include <stdlib.h>
int piClassicDiscover(uintptr_t handle, char **output);
int piClassicPair(uintptr_t handle, const char *address);
*/
import "C"

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"runtime/cgo"
	"strings"
	"sync"
	"time"
	"unsafe"
)

type darwinOperation struct {
	ctx     context.Context
	request func(PairingPrompt) (string, error)
}

type darwinMessage struct {
	Kind    string          `json:"kind"`
	Prompt  PairingPrompt   `json:"prompt,omitempty"`
	Value   string          `json:"value,omitempty"`
	Reject  bool            `json:"reject,omitempty"`
	Status  int             `json:"status,omitempty"`
	Devices json.RawMessage `json:"devices,omitempty"`
}

func init() {
	mode := os.Getenv("PI_PANEL_BLUETOOTH_HELPER")
	if mode != "discover" && mode != "pair" {
		return
	}
	runtime.LockOSThread()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	replies := make(chan darwinMessage, 1)
	var outputMu sync.Mutex
	encoder := json.NewEncoder(os.Stdout)
	send := func(message darwinMessage) error {
		outputMu.Lock()
		defer outputMu.Unlock()
		return encoder.Encode(message)
	}
	go func() {
		decoder := json.NewDecoder(os.Stdin)
		for {
			var message darwinMessage
			if err := decoder.Decode(&message); err != nil {
				cancel()
				return
			}
			if message.Kind == "cancel" {
				cancel()
				return
			}
			select {
			case replies <- message:
			case <-ctx.Done():
				return
			}
		}
	}()
	op := &darwinOperation{ctx: ctx}
	op.request = func(prompt PairingPrompt) (string, error) {
		if err := send(darwinMessage{Kind: "prompt", Prompt: prompt}); err != nil {
			return "", err
		}
		if prompt.Kind == "display_pin" || prompt.Kind == "display_passkey" {
			return "", nil
		}
		select {
		case reply := <-replies:
			if reply.Reject {
				return "", errors.New("用户拒绝配对")
			}
			return reply.Value, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	handle := cgo.NewHandle(op)
	var result darwinMessage
	result.Kind = "result"
	if mode == "discover" {
		var raw *C.char
		result.Status = int(C.piClassicDiscover(C.uintptr_t(handle), &raw))
		if raw != nil {
			result.Devices = json.RawMessage(C.GoString(raw))
			C.free(unsafe.Pointer(raw))
		}
	} else {
		address := C.CString(os.Getenv("PI_PANEL_BLUETOOTH_ADDRESS"))
		result.Status = int(C.piClassicPair(C.uintptr_t(handle), address))
		C.free(unsafe.Pointer(address))
	}
	handle.Delete()
	if err := send(result); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func runDarwinHelper(ctx context.Context, mode, address string, request func(PairingPrompt) (string, error)) (darwinMessage, error) {
	executable, err := os.Executable()
	if err != nil {
		return darwinMessage{}, err
	}
	cmd := exec.Command(executable)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "PI_PANEL_BLUETOOTH_HELPER=") && !strings.HasPrefix(entry, "PI_PANEL_BLUETOOTH_ADDRESS=") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "PI_PANEL_BLUETOOTH_HELPER="+mode, "PI_PANEL_BLUETOOTH_ADDRESS="+address)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return darwinMessage{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return darwinMessage{}, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return darwinMessage{}, err
	}
	var sendMu sync.Mutex
	send := func(message darwinMessage) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		return json.NewEncoder(stdin).Encode(message)
	}
	finished := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = send(darwinMessage{Kind: "cancel"})
			select {
			case <-finished:
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
			}
		case <-finished:
		}
	}()
	decoder := json.NewDecoder(bufio.NewReader(stdout))
	var result darwinMessage
	for {
		var message darwinMessage
		if err = decoder.Decode(&message); err != nil {
			break
		}
		if message.Kind == "result" {
			result = message
			break
		}
		if message.Kind != "prompt" || request == nil {
			err = errors.New("蓝牙配对代理返回无效消息")
			break
		}
		value, promptErr := request(message.Prompt)
		if message.Prompt.Kind == "display_pin" || message.Prompt.Kind == "display_passkey" {
			if promptErr != nil {
				err = promptErr
				break
			}
			continue
		}
		if sendErr := send(darwinMessage{Kind: "reply", Value: value, Reject: promptErr != nil}); sendErr != nil {
			err = sendErr
			break
		}
	}
	close(finished)
	stdin.Close()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return darwinMessage{}, ctx.Err()
	}
	if err != nil || waitErr != nil {
		return darwinMessage{}, errors.Join(err, waitErr)
	}
	if result.Status != 0 {
		return darwinMessage{}, fmt.Errorf("蓝牙%s失败: %d", mode, result.Status)
	}
	return result, nil
}

//export goBluetoothCancelled
func goBluetoothCancelled(handle C.uintptr_t) C.int {
	op := cgo.Handle(handle).Value().(*darwinOperation)
	if op.ctx.Err() != nil {
		return 1
	}
	return 0
}

//export goBluetoothPrompt
func goBluetoothPrompt(handle C.uintptr_t, kind *C.char, passkey *C.char, entered C.ushort) *C.char {
	op := cgo.Handle(handle).Value().(*darwinOperation)
	if op.request == nil || op.ctx.Err() != nil {
		return nil
	}
	value, err := op.request(PairingPrompt{Kind: C.GoString(kind), Passkey: C.GoString(passkey), Entered: uint16(entered)})
	if err != nil {
		return nil
	}
	return C.CString(value)
}

func (n *native) DiscoverClassic(ctx context.Context) ([]Candidate, error) {
	select {
	case n.gate <- struct{}{}:
		defer func() { <-n.gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	records, err := readClassicDevices(ctx)
	if err != nil {
		return nil, err
	}
	firmwareVersions := make(map[string]string, len(records))
	for _, record := range records {
		if record.device.FirmwareVersion != "" {
			firmwareVersions[record.device.ID] = record.device.FirmwareVersion
		}
	}
	result, err := runDarwinHelper(ctx, "discover", "", nil)
	if err != nil {
		return nil, err
	}
	var found []struct {
		Name    string `json:"name"`
		Address string `json:"address"`
		Class   uint32 `json:"class"`
		Paired  bool   `json:"paired"`
	}
	if result.Devices == nil {
		return nil, errors.New("蓝牙扫描未返回结果")
	}
	if err := json.Unmarshal(result.Devices, &found); err != nil {
		return nil, fmt.Errorf("解析蓝牙扫描结果: %w", err)
	}
	byID := make(map[string]Candidate)
	for _, item := range found {
		kind := classicKind(item.Class)
		if item.Name == "" {
			item.Name = "未命名蓝牙设备"
		}
		device, err := classicDevice(item.Name, item.Address, kind)
		if err != nil {
			continue
		}
		device.FirmwareVersion = firmwareVersions[device.ID]
		if _, exists := byID[device.ID]; !exists {
			byID[device.ID] = Candidate{Device: device, Paired: item.Paired}
		}
	}
	candidates := make([]Candidate, 0, len(byID))
	for _, candidate := range byID {
		candidates = append(candidates, candidate)
	}
	return candidates, nil
}

func (n *native) PairClassic(ctx context.Context, device Device, request func(PairingPrompt) (string, error)) error {
	if err := Validate(device); err != nil || !strings.HasPrefix(device.ID, "classic-") {
		return errors.New("蓝牙设备标识无效")
	}
	select {
	case n.gate <- struct{}{}:
		defer func() { <-n.gate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	var parts []string
	for i := 0; i < len(device.MAC); i += 2 {
		parts = append(parts, device.MAC[i:i+2])
	}
	_, err := runDarwinHelper(ctx, "pair", strings.Join(parts, ":"), request)
	return err
}
