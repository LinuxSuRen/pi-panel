//go:build linux

package xiaomi

import (
	"context"
	"encoding/hex"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNormalizeGATTMAC(t *testing.T) {
	cases := map[string]string{
		"98:17:1a:5c:88:9e": "98:17:1A:5C:88:9E",
		"98171A5C889E":      "98:17:1A:5C:88:9E",
		"98-17-1A-5C-88-9E": "98:17:1A:5C:88:9E",
		" 98171a5c889e ":    "98:17:1A:5C:88:9E",
	}
	for input, want := range cases {
		if got, err := normalizeGATTMAC(input); err != nil || got != want {
			t.Errorf("normalizeGATTMAC(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{"", "98:17:1A", "98:17:1A:5C:88:9G", "not-a-mac"} {
		if _, err := normalizeGATTMAC(input); err == nil {
			t.Errorf("normalizeGATTMAC(%q) accepted", input)
		}
	}
}

func TestOpenGATTMeshDoesNotTouchHardware(t *testing.T) {
	client, err := OpenGATTMesh(nil)
	if err != nil {
		t.Fatalf("OpenGATTMesh: %v", err)
	}
	if client == nil {
		t.Fatal("OpenGATTMesh returned nil client")
	}
	// 参数校验必须在连接之前完成，因此在没有蓝牙适配器的 CI 上也能安全执行。
	if err := client.SetPower(context.Background(), "98:17:1A:5C:88:9E", []byte("short"), 2, 1, true); err == nil {
		t.Fatal("short LTMK accepted")
	}
	if err := client.SetPower(context.Background(), "bad", make([]byte, 32), 2, 1, true); err == nil {
		t.Fatal("bad MAC accepted")
	}
}

// TestGATTSetPowerIntegration 需要真实插座，默认跳过。
//
//	PI_PANEL_GATT_IT=1 \
//	PI_PANEL_GATT_MAC=98:17:1A:5C:88:9E \
//	PI_PANEL_GATT_LTMK=<64 hex> \
//	[PI_PANEL_GATT_ON=1] [PI_PANEL_GATT_FORCE=1] [PI_PANEL_GATT_SIID=2] [PI_PANEL_GATT_PIID=1] \
//	go test ./internal/xiaomi/ -run TestGATTSetPowerIntegration -v
func TestGATTSetPowerIntegration(t *testing.T) {
	if os.Getenv("PI_PANEL_GATT_IT") != "1" {
		t.Skip("设置 PI_PANEL_GATT_IT=1 后在装有 BlueZ 的 Linux 上运行真实设备测试")
	}
	if os.Getenv("PI_PANEL_GATT_DEBUG") == "1" {
		slog.SetLogLoggerLevel(slog.LevelDebug)
	}
	mac := os.Getenv("PI_PANEL_GATT_MAC")
	ltmk, err := hexDecodeEnv("PI_PANEL_GATT_LTMK")
	if err != nil {
		t.Fatalf("读取 PI_PANEL_GATT_LTMK: %v", err)
	}
	if len(ltmk) != miotLTMKLength {
		t.Fatalf("PI_PANEL_GATT_LTMK 必须为 32 字节，实际 %d", len(ltmk))
	}
	siid := envInt(t, "PI_PANEL_GATT_SIID", 2)
	piid := envInt(t, "PI_PANEL_GATT_PIID", 1)
	rawOn := os.Getenv("PI_PANEL_GATT_ON")
	if rawOn != "0" && rawOn != "1" {
		t.Skip("必须显式设置 PI_PANEL_GATT_ON=0 或 1，避免真实设备测试意外改变插座状态")
	}
	on := rawOn == "1"
	// force=1 时写入与当前状态相同的值，验证 SET 路径但不改变继电器状态。
	force := os.Getenv("PI_PANEL_GATT_FORCE") == "1"

	client, err := OpenGATTMesh(nil)
	if err != nil {
		t.Fatalf("OpenGATTMesh: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := client.setPower(ctx, mac, ltmk, siid, piid, on, force); err != nil {
		t.Fatalf("setPower: %v", err)
	}
}

func hexDecodeEnv(name string) ([]byte, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return nil, nil
	}
	return hex.DecodeString(raw)
}

func envInt(t *testing.T, name string, fallback int) int {
	t.Helper()
	raw := os.Getenv(name)
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		t.Fatalf("%s 不是整数: %v", name, err)
	}
	return value
}
