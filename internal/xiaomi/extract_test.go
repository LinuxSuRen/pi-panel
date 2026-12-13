package xiaomi

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestParseIVIndex(t *testing.T) {
	maxIV := clampIV(int64(math.MaxUint32))
	tests := []struct {
		name string
		raw  any
		want int
	}{
		{"missing", nil, 0},
		{"number", float64(26), 26},
		{"decimal string", "26", 26},
		{"hex prefix", "0x0000001a", 26},
		{"eight hex digits", "0000001A", 26},
		{"json number", json.Number("42"), 42},
		{"max", "4294967295", maxIV},
		{"clamped hex", "0xffffffff", maxIV},
		{"negative", "-1", 0},
		{"garbage", "not-a-number", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseIVIndex(tt.raw); got != tt.want {
				t.Fatalf("parseIVIndex(%v) = %d, want %d", tt.raw, got, tt.want)
			}
		})
	}
}

func TestParseMeshAddress(t *testing.T) {
	tests := []struct {
		name   string
		raw    any
		want   uint16
		wantOK bool
	}{
		{"number", float64(18), 18, true},
		{"numeric string", "18", 18, true},
		{"hex string", "0x12", 18, true},
		{"json number", json.Number("18"), 18, true},
		{"max", float64(65535), 65535, true},
		{"zero", float64(0), 0, false},
		{"negative", float64(-1), 0, false},
		{"out of range", float64(70000), 0, false},
		{"empty", "", 0, false},
		{"garbage", "not-an-address", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseMeshAddress(tt.raw)
			if got != tt.want || ok != tt.wantOK {
				t.Fatalf("parseMeshAddress(%v) = %d/%v, want %d/%v", tt.raw, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestExtractHexKeyFallbacks(t *testing.T) {
	const key = "00112233445566778899aabbccddeeff"
	tests := []struct {
		name string
		ctl  map[string]any
		want string
	}{
		{
			name: "object",
			ctl:  map[string]any{"primary_netkey": map[string]any{"key": strings.ToUpper(key)}},
			want: key,
		},
		{
			name: "flat field",
			ctl:  map[string]any{"net_key": key},
			want: key,
		},
		{
			name: "list of objects",
			ctl:  map[string]any{"net_keys": []any{map[string]any{"key": key}}},
			want: key,
		},
		{
			name: "list of strings",
			ctl:  map[string]any{"netkey_list": []any{"bad", key}},
			want: key,
		},
		{
			name: "invalid keys skipped",
			ctl:  map[string]any{"primary_netkey": map[string]any{"key": "abcd"}, "netkey": "not-hex"},
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractHexKey(tt.ctl, "primary_netkey", []string{"net_key", "netkey"}, "net_keys", "netkey_list")
			if got != tt.want {
				t.Fatalf("extractHexKey = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDecodeDeviceRows(t *testing.T) {
	raw := json.RawMessage(`{"list":[
		{"did":"mesh-1","name":"Switch","model":"linp.switch.wq3","mac":"aa:bb:cc:dd:ee:ff","room_name":"Kitchen","urn":"urn:x:0000C812:1","pid":16},
		{"did":"mesh-2","name":"Light","room":"Bedroom"},
		"junk",
		{"name":"missing did"}
	]}`)
	rows, err := decodeDeviceRows(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want 2", rows)
	}
	if rows[0].Room != "Kitchen" || rows[0].PID != "16" {
		t.Fatalf("row 0 = %+v", rows[0])
	}
	if rows[1].Room != "Bedroom" {
		t.Fatalf("row 1 room = %q", rows[1].Room)
	}
}

func TestDecodeDeviceRowsNull(t *testing.T) {
	rows, err := decodeDeviceRows(json.RawMessage("null"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestMeshUnicastFieldFallbacks(t *testing.T) {
	for _, field := range []string{"pri_address", "unicast_address", "uni_address", "address", "addr"} {
		t.Run(field, func(t *testing.T) {
			got, ok := meshUnicast(map[string]any{field: "0x0012"}, deviceRow{})
			if !ok || got != 0x12 {
				t.Fatalf("meshUnicast(%s) = %d/%v", field, got, ok)
			}
		})
	}
	// Some responses expose the address only on the device list row.
	row := deviceRow{raw: map[string]any{"addr": float64(7)}}
	if got, ok := meshUnicast(nil, row); !ok || got != 7 {
		t.Fatalf("row fallback = %d/%v, want 7/true", got, ok)
	}
	if _, ok := meshUnicast(nil, deviceRow{}); ok {
		t.Fatal("missing address reported as present")
	}
}

func TestHasMeshMarkers(t *testing.T) {
	cases := []struct {
		name   string
		detail map[string]any
		want   bool
	}{
		{"appkey list", map[string]any{"appkey_id_list": []any{map[string]any{"net_id": "1"}}}, true},
		{"dev key", map[string]any{"dev_key": "00112233445566778899aabbccddeeff"}, true},
		{"members", map[string]any{"members": []any{"a", "b"}}, true},
		{"mac only", map[string]any{"mac": "aa:bb:cc:dd:ee:ff"}, false},
		{"nil", nil, false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasMeshMarkers(tt.detail); got != tt.want {
				t.Fatalf("hasMeshMarkers = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLooksLikeMesh(t *testing.T) {
	cases := []struct {
		name string
		row  deviceRow
		want bool
	}{
		{"mesh urn", deviceRow{URN: "urn:miot-spec-v2:device:switch:0000A00D:linp-switch:0000C812:1"}, true},
		{"pid 16", deviceRow{PID: "16"}, true},
		{"pid 21", deviceRow{PID: "21"}, true},
		{"mesh model", deviceRow{Model: "linp.switch.wq3"}, true},
		{"camera", deviceRow{Model: "xiaomi.camera.x"}, false},
		{"router", deviceRow{Model: "xiaomi.router.x"}, false},
		{"has ip", deviceRow{Model: "linp.switch.wq3", LocalIP: "192.168.1.2"}, false},
		{"gateway did", deviceRow{DID: "lumi.123", Model: "lumi.switch"}, false},
		{"blt did", deviceRow{DID: "blt.3.abc", PID: "16"}, false},
		{"pid 17", deviceRow{PID: "17", URN: "urn:x:0000C812:1"}, false},
		{"aqara numeric did", deviceRow{DID: "123456", Model: "aqara.switch"}, true},
		{"aqara gateway did", deviceRow{DID: "aqara.abc", Model: "aqara.switch"}, false},
		{"empty", deviceRow{}, false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.row.looksLikeMesh(); got != tt.want {
				t.Fatalf("looksLikeMesh = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNormalizeMAC(t *testing.T) {
	cases := map[string]string{
		"aa:bb:cc:dd:ee:ff": "AABBCCDDEEFF",
		"AABBCCDDEEFF":      "AABBCCDDEEFF",
		"AA-BB-CC-DD-EE-FF": "AABBCCDDEEFF",
		"":                  "",
		"not-a-mac":         "",
	}
	for input, want := range cases {
		if got := normalizeMAC(input); got != want {
			t.Fatalf("normalizeMAC(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestParseLoginBody(t *testing.T) {
	env, err := parseLoginBody([]byte("&&&START&&&" + `{"code":0,"lp":"https://example.com/lp","loginUrl":"https://example.com/login","qr":"https://example.com/qr.png","timeout":300}`))
	if err != nil {
		t.Fatal(err)
	}
	if env.LP != "https://example.com/lp" || env.LoginURL != "https://example.com/login" ||
		env.QR != "https://example.com/qr.png" || env.Timeout != 300 {
		t.Fatalf("envelope = %+v", env)
	}

	if _, err := parseLoginBody([]byte(`{"code":70016,"desc":"expired"}`)); err == nil {
		t.Fatal("error code accepted")
	}
	if _, err := parseLoginBody([]byte(`{"code":0,"lp":""}`)); err == nil {
		t.Fatal("missing login URLs accepted")
	}
}
