package xiaomi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

const maxDeviceDetails = 200

// MeshKeys is the Bluetooth Mesh material extracted from one Xiaomi account.
type MeshKeys struct {
	NetKey  string       `json:"net_key"`
	AppKey  string       `json:"app_key"`
	IVIndex int          `json:"iv_index"`
	Devices []MeshDevice `json:"devices"`
}

// MeshDevice is one paired device enriched with its Mesh unicast address when
// the cloud exposes it. MAC is 12 uppercase hex digits without separators.
type MeshDevice struct {
	DID        string `json:"did"`
	Name       string `json:"name"`
	Model      string `json:"model"`
	MAC        string `json:"mac,omitempty"`
	Room       string `json:"room,omitempty"`
	Unicast    uint16 `json:"unicast,omitempty"`
	HasUnicast bool   `json:"has_unicast"`
	// GattLTMK is the per-device BLE GATT local transport master key returned by
	// Mi Home for direct GATT control; DeviceKey is the mesh device key. Both
	// are secrets and must never be logged.
	GattLTMK  string `json:"gatt_ltmk,omitempty"`
	DeviceKey string `json:"device_key,omitempty"`
}

type deviceRow struct {
	DID     string
	Name    string
	Model   string
	MAC     string
	Room    string
	URN     string
	PID     string
	LocalIP string
	BSSID   string
	SSID    string
	raw     map[string]any
}

// extractMeshKeys reads the family Mesh keys and the account's device list,
// then asks query_dev for each Mesh-looking device's unicast address.
func (c *CloudClient) extractMeshKeys(ctx context.Context, client *http.Client, creds credentials) (*MeshKeys, error) {
	ctlRaw, err := c.apiPost(ctx, client, creds, "/v2/blemesh/ctl_info", map[string]any{})
	if err != nil {
		return nil, fmt.Errorf("读取 Mesh 密钥失败: %w", err)
	}
	keys := &MeshKeys{Devices: []MeshDevice{}}
	if ctl := decodeObject(ctlRaw); ctl != nil {
		keys.NetKey = extractHexKey(ctl, "primary_netkey", []string{"net_key", "netkey"}, "net_keys", "netkey_list")
		keys.AppKey = extractHexKey(ctl, "ctl_appkey", []string{"app_key", "appkey"}, "app_keys", "appkey_list")
		keys.IVIndex = parseIVIndex(ctl["iv_index"])
	}

	devRaw, err := c.apiPost(ctx, client, creds, "/home/device_list", map[string]any{
		"getVirtualModel":    true,
		"getHuamiDevices":    1,
		"get_split_device":   true,
		"get_third_device":   true,
		"support_smart_home": true,
	})
	if err != nil {
		return nil, fmt.Errorf("读取米家设备列表失败: %w", err)
	}
	rows, err := decodeDeviceRows(devRaw)
	if err != nil {
		return nil, fmt.Errorf("解析米家设备列表失败: %w", err)
	}
	keys.Devices = c.queryMeshDevices(ctx, client, creds, rows)
	if keys.NetKey == "" && keys.AppKey == "" && len(keys.Devices) == 0 {
		return nil, errors.New("当前账号下未找到蓝牙 Mesh 密钥或设备")
	}
	return keys, nil
}

func decodeObject(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil
	}
	return obj
}

func decodeDeviceRows(raw json.RawMessage) ([]deviceRow, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var payload struct {
		List []json.RawMessage `json:"list"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	rows := make([]deviceRow, 0, len(payload.List))
	for _, item := range payload.List {
		var obj map[string]any
		if err := json.Unmarshal(item, &obj); err != nil {
			continue
		}
		did := mapString(obj, "did")
		if did == "" {
			continue
		}
		rows = append(rows, deviceRow{
			DID:     did,
			Name:    mapString(obj, "name"),
			Model:   mapString(obj, "model"),
			MAC:     mapString(obj, "mac"),
			Room:    mapString(obj, "room_name", "room"),
			URN:     mapString(obj, "urn", "spec_type"),
			PID:     mapString(obj, "pid"),
			LocalIP: mapString(obj, "localip", "local_ip"),
			BSSID:   mapString(obj, "bssid"),
			SSID:    mapString(obj, "ssid"),
			raw:     obj,
		})
	}
	return rows, nil
}

func (c *CloudClient) queryMeshDevices(ctx context.Context, client *http.Client, creds credentials, rows []deviceRow) []MeshDevice {
	slog.Info("[xiaomi] 云端设备列表", "count", len(rows))
	for _, row := range rows {
		slog.Info("[xiaomi] 设备行", "did", row.DID, "name", row.Name, "model", row.Model,
			"pid", row.PID, "urn", row.URN, "has_ip", row.LocalIP != "", "looks_mesh", row.looksLikeMesh())
	}
	candidates := make([]deviceRow, 0, len(rows))
	for _, row := range rows {
		if row.DID == "" {
			continue
		}
		// query_dev is the authoritative test: ask about anything that is not
		// obviously a Wi-Fi/IR gateway. Model prefixes are only a fallback
		// hint because new ecosystem brands (e.g. yutai) keep appearing.
		if !row.looksLikeMesh() && !row.maybeBleOnly() {
			continue
		}
		candidates = append(candidates, row)
		if len(candidates) >= maxDeviceDetails {
			break
		}
	}
	if len(candidates) == 0 {
		return []MeshDevice{}
	}

	details := make([]map[string]any, len(candidates))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i := range candidates {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			raw, err := c.apiPost(ctx, client, creds, "/v2/blemesh/query_dev", map[string]any{
				"did": candidates[i].DID,
			})
			if err != nil {
				return
			}
			details[i] = decodeObject(raw)
		}(i)
	}
	wg.Wait()

	devices := make([]MeshDevice, 0, len(candidates))
	for i, row := range candidates {
		detail := details[i]
		if !row.isMesh(detail) {
			slog.Info("[xiaomi] 跳过非 Mesh 设备", "did", row.DID, "model", row.Model)
			continue
		}
		device := MeshDevice{
			DID:   row.DID,
			Name:  row.Name,
			Model: row.Model,
			MAC:   normalizeMAC(row.MAC),
		}
		if device.MAC == "" {
			device.MAC = normalizeMAC(mapString(detail, "mac"))
		}
		device.Room = row.Room
		device.Unicast, device.HasUnicast = meshUnicast(detail, row)
		device.GattLTMK = mapString(detail, "gatt_ltmk", "ltmk")
		device.DeviceKey = mapString(detail, "device_key")
		detailKeys := make([]string, 0, len(detail))
		for k := range detail {
			detailKeys = append(detailKeys, k)
		}
		slog.Info("[xiaomi] query_dev", "did", row.DID, "model", row.Model,
			"has_unicast", device.HasUnicast, "unicast", device.Unicast, "detail_keys", detailKeys)
		if device.Name == "" {
			if device.HasUnicast {
				device.Name = fmt.Sprintf("Mesh 0x%04X", device.Unicast)
			} else {
				device.Name = device.DID
			}
		}
		devices = append(devices, device)
	}
	return devices
}

func (r deviceRow) looksLikeMesh() bool {
	did := strings.ToLower(r.DID)
	for _, prefix := range nonMeshDIDPrefixes {
		if strings.HasPrefix(did, prefix) {
			return false
		}
	}
	// pid 16/21 are Mi Home's Bluetooth Mesh product classes; some Mesh plugs
	// also report localip/BSSID metadata inherited from the home gateway, so
	// the class must win over the Wi-Fi heuristics (verified with
	// yutai.plug.fsov7m, which carries has_ip=true yet is a BLE Mesh node).
	if r.PID == "16" || r.PID == "21" {
		return true
	}
	// A device with its own network address is a gateway/Wi-Fi product, not a
	// Bluetooth Mesh node.
	if r.LocalIP != "" || r.BSSID != "" || r.SSID != "" {
		return false
	}
	model := strings.ToLower(r.Model)
	if model == "xiaomi.light.bar2" || strings.Contains(model, ".virtual") {
		return false
	}
	// Explicit Mesh product categories: plugs and wall switches named
	// "<brand>.plug.<model>" / "<brand>.switch.<model>" are BLE Mesh nodes even
	// when the brand prefix is not in the list above (verified with
	// yutai.plug.fsov7m and ax01.switch.bln31).
	if strings.Contains(model, ".plug.") || strings.Contains(model, ".switch.") ||
		strings.Contains(model, "blemesh") || strings.Contains(model, "mesh") {
		return true
	}
	hasMeshURN := strings.Contains(strings.ToLower(r.URN), ":0000c8")
	switch r.PID {
	case "16", "21":
		return true
	case "17":
		return false
	case "":
		// Fall through to the URN/model heuristics.
	default:
		if hasMeshURN {
			return true
		}
		return r.PID == "8" && strings.Contains(model, "mesh")
	}
	if hasMeshURN {
		return true
	}
	if model == "" {
		return false
	}
	for _, token := range nonMeshModelTokens {
		if strings.Contains(model, token) {
			return false
		}
	}
	if (strings.HasPrefix(model, "lumi.") || strings.HasPrefix(model, "aqara.")) && !isDigits(did) {
		return false
	}
	for _, prefix := range meshModelPrefixes {
		if strings.HasPrefix(model, prefix) {
			return true
		}
	}
	return false
}

// maybeBleOnly reports whether a row could be a BLE device even though its
// model prefix is unknown: no Wi-Fi coordinates, no gateway-only DID and no
// obviously non-BLE category token.
func (r deviceRow) maybeBleOnly() bool {
	if r.PID == "16" || r.PID == "21" {
		return true
	}
	if r.LocalIP != "" || r.BSSID != "" || r.SSID != "" {
		return false
	}
	model := strings.ToLower(r.Model)
	if model == "" {
		return false
	}
	for _, token := range nonMeshModelTokens {
		if strings.Contains(model, token) {
			return false
		}
	}
	if strings.Contains(model, "gateway") || strings.Contains(model, "virtual") {
		return false
	}
	return true
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (r deviceRow) isMesh(detail map[string]any) bool {
	if _, ok := meshUnicast(detail, r); ok {
		return true
	}
	if hasMeshMarkers(detail) {
		return true
	}
	return r.looksLikeMesh()
}

func hasMeshMarkers(detail map[string]any) bool {
	if detail == nil {
		return false
	}
	if list, ok := detail["appkey_id_list"].([]any); ok && len(list) > 0 {
		return true
	}
	if validHex32(mapString(detail, "dev_key", "device_key")) != "" {
		return true
	}
	if list, ok := detail["members"].([]any); ok && len(list) > 0 {
		return true
	}
	return false
}

func meshUnicast(detail map[string]any, row deviceRow) (uint16, bool) {
	fields := []string{"pri_address", "unicast_address", "uni_address", "address", "addr"}
	for _, field := range fields {
		if value, ok := parseMeshAddress(detail[field]); ok {
			return value, true
		}
	}
	// A few firmware variants only expose the address on the device row.
	for _, field := range fields {
		if value, ok := parseMeshAddress(row.raw[field]); ok {
			return value, true
		}
	}
	return 0, false
}

func parseMeshAddress(raw any) (uint16, bool) {
	switch value := raw.(type) {
	case nil:
		return 0, false
	case float64:
		if value < 1 || value > math.MaxUint16 || value != math.Trunc(value) {
			return 0, false
		}
		return uint16(value), true
	case json.Number:
		n, err := strconv.ParseUint(string(value), 10, 16)
		if err != nil || n == 0 {
			return 0, false
		}
		return uint16(n), true
	case int:
		if value < 1 || value > math.MaxUint16 {
			return 0, false
		}
		return uint16(value), true
	case uint16:
		if value == 0 {
			return 0, false
		}
		return value, true
	case string:
		return parseMeshAddressString(value)
	default:
		return 0, false
	}
}

func parseMeshAddressString(raw string) (uint16, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	base := 10
	if strings.HasPrefix(strings.ToLower(s), "0x") {
		s = s[2:]
		base = 16
	} else if hasHexLetter(s) {
		base = 16
	}
	n, err := strconv.ParseUint(s, base, 16)
	if err != nil || n == 0 {
		return 0, false
	}
	return uint16(n), true
}

func parseIVIndex(raw any) int {
	switch v := raw.(type) {
	case nil:
		return 0
	case float64:
		if v < 0 {
			return 0
		}
		if v > math.MaxUint32 {
			v = math.MaxUint32
		}
		return clampIV(int64(v))
	case json.Number:
		if n, err := strconv.ParseInt(string(v), 10, 64); err == nil {
			return clampIV(n)
		}
		return 0
	case int:
		return clampIV(int64(v))
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return 0
		}
		base := 10
		if strings.HasPrefix(strings.ToLower(s), "0x") {
			s = s[2:]
			base = 16
		} else if len(s) == 8 && isHex(s) {
			base = 16
		}
		n, err := strconv.ParseInt(s, base, 64)
		if err != nil {
			return 0
		}
		return clampIV(n)
	default:
		return 0
	}
}

func clampIV(n int64) int {
	if n < 0 {
		return 0
	}
	if n > math.MaxUint32 {
		n = math.MaxUint32
	}
	if n > int64(math.MaxInt) {
		n = int64(math.MaxInt)
	}
	return int(n)
}

func extractHexKey(ctl map[string]any, objectKey string, flatKeys []string, listKeys ...string) string {
	if object, ok := ctl[objectKey].(map[string]any); ok {
		if key := validHex32(mapString(object, "key")); key != "" {
			return key
		}
	}
	for _, flat := range flatKeys {
		if key := validHex32(mapString(ctl, flat)); key != "" {
			return key
		}
	}
	for _, listKey := range listKeys {
		list, ok := ctl[listKey].([]any)
		if !ok {
			continue
		}
		for _, item := range list {
			if key := validHex32(listItemKey(item)); key != "" {
				return key
			}
		}
	}
	return ""
}

func listItemKey(item any) string {
	switch value := item.(type) {
	case string:
		return value
	case map[string]any:
		return mapString(value, "key")
	default:
		return ""
	}
}

func validHex32(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	if strings.HasPrefix(s, "0x") {
		s = s[2:]
	}
	if len(s) != 32 || !isHex(s) {
		return ""
	}
	return s
}

func normalizeMAC(raw string) string {
	var digits strings.Builder
	for _, r := range strings.ToLower(raw) {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') {
			digits.WriteRune(r)
		}
	}
	if digits.Len() != 12 {
		return ""
	}
	return strings.ToUpper(digits.String())
}

func isHex(s string) bool {
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

func hasHexLetter(s string) bool {
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'f' {
			return true
		}
	}
	return false
}

func mapString(obj map[string]any, keys ...string) string {
	if obj == nil {
		return ""
	}
	for _, key := range keys {
		value, ok := obj[key]
		if !ok || value == nil {
			continue
		}
		switch typed := value.(type) {
		case string:
			if trimmed := strings.TrimSpace(typed); trimmed != "" {
				return trimmed
			}
		case float64:
			return strconv.FormatFloat(typed, 'f', -1, 64)
		case int:
			return strconv.Itoa(typed)
		case int64:
			return strconv.FormatInt(typed, 10)
		case json.Number:
			return string(typed)
		case bool:
			return strconv.FormatBool(typed)
		}
	}
	return ""
}

func mapInt(obj map[string]any, keys ...string) int {
	if obj == nil {
		return 0
	}
	for _, key := range keys {
		if value, ok := obj[key]; ok {
			return anyInt(value)
		}
	}
	return 0
}

func anyInt(value any) int {
	switch typed := value.(type) {
	case nil:
		return 0
	case float64:
		if typed != math.Trunc(typed) || typed < math.MinInt32 || typed > math.MaxInt32 {
			return 0
		}
		return int(typed)
	case json.Number:
		n, err := strconv.ParseInt(string(typed), 10, 32)
		if err != nil {
			return 0
		}
		return int(n)
	case int:
		return typed
	case string:
		s := strings.TrimSpace(typed)
		if s == "" {
			return 0
		}
		n, err := strconv.ParseInt(s, 10, 32)
		if err != nil {
			if strings.HasPrefix(strings.ToLower(s), "0x") {
				if v, hexErr := strconv.ParseInt(s[2:], 16, 32); hexErr == nil {
					return int(v)
				}
			}
			return 0
		}
		return int(n)
	default:
		return 0
	}
}

// meshModelPrefixes are the Xiaomi ecosystem model prefixes that commonly
// identify Bluetooth Mesh nodes. They are a hint only: query_dev is the
// authoritative source for the unicast address.
var meshModelPrefixes = []string{
	"xiaomi.", "mijia.", "lumi.", "aqara.", "linp.", "yeelink.", "yilai.",
	"ptx.", "lemesh.", "leshi.", "iot.", "qudian.", "dooya.", "babai.",
	"opple.", "philips.", "nvc.", "nvcsmt.", "cuco.", "giot.", "090615.",
	"lipro.", "aupu.", "novo.", "isa.", "zimi.", "yutai.", "smarto.", "jx.",
}

// nonMeshDIDPrefixes identify gateway, Wi-Fi and virtual-group entries that
// are never Bluetooth Mesh nodes.
var nonMeshDIDPrefixes = []string{"blt.", "miwifi.", "lumi.", "ir.", "group."}

// nonMeshModelTokens exclude Wi-Fi/IR/audio categories that share the same
// model namespace as Mesh devices.
var nonMeshModelTokens = []string{
	".wifispeaker.", ".camera.", ".router.", ".tv.", ".projector.", ".vacuum.",
	".ir.", ".gateway.", ".scales.", ".kettle.", ".plantmonitor.", ".toothbrush.",
	".watch.", ".band.",
}
