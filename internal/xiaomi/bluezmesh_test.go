package xiaomi

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
)

// TestMeshElementPropertiesRequireVendorModels 是 BlueZ 5.82 的回归测试。
//
// daemon 侧的 get_element_properties() 要求 Index/Models/VendorModels 三者同时存在，
// 缺 VendorModels 时 Attach 只会返回笼统的 "Attach failed"，默认日志没有任何线索。
func TestMeshElementPropertiesRequireVendorModels(t *testing.T) {
	props := meshElementProperties(0, defaultMeshModels())

	for _, key := range []string{"Index", "Models", "VendorModels"} {
		if _, ok := props[key]; !ok {
			t.Errorf("Element1 属性缺少 %s，BlueZ 会拒绝 Attach", key)
		}
	}
	if got := props["Index"].Value(); got != byte(0) {
		t.Errorf("Index = %v, want byte(0)", got)
	}

	vendors, ok := props["VendorModels"].Value().([]meshVendorModel)
	if !ok {
		t.Fatalf("VendorModels 类型为 %T, want []meshVendorModel", props["VendorModels"].Value())
	}
	if len(vendors) != 0 {
		t.Errorf("VendorModels 应为空数组（本节点没有厂商自定义模型），实际 %d 项", len(vendors))
	}
}

// TestDefaultMeshModelsOptionKeys 守住另一个坑：Models 的 options 只允许
// Publish / Subscribe，其他键会让 get_model_options() 直接失败。
func TestDefaultMeshModelsOptionKeys(t *testing.T) {
	models := defaultMeshModels()
	if len(models) == 0 {
		t.Fatal("元素上至少要声明一个模型")
	}

	seen := map[uint16]bool{}
	for _, mod := range models {
		if seen[mod.ID] {
			t.Errorf("模型 0x%04X 重复声明，daemon 会拒绝 Attach", mod.ID)
		}
		seen[mod.ID] = true

		for key, val := range mod.Options {
			if key != "Publish" && key != "Subscribe" {
				t.Errorf("模型 0x%04X 的 options 出现非法键 %q", mod.ID, key)
			}
			if _, ok := val.Value().(bool); !ok {
				t.Errorf("模型 0x%04X 的 %s 应为 bool, 实际 %T", mod.ID, key, val.Value())
			}
		}
	}

	// 发送 OnOff 只需要被控设备侧有模型，但本地声明 OnOff 客户端便于将来接收状态。
	for _, id := range []uint16{meshModelGenOnOffSrv, meshModelGenOnOffCli} {
		if !seen[id] {
			t.Errorf("缺少 Gen OnOff 模型 0x%04X", id)
		}
	}
}

// TestConfigAppKeyAddPDU 校验 Config AppKey Add 的位打包。
//
// 解码方式与 daemon 的 cfg_appkey_msg() 一致：
//
//	n_idx = l_get_le16(pkt) & 0xfff
//	a_idx = l_get_le16(pkt+1) >> 4
func TestConfigAppKeyAddPDU(t *testing.T) {
	key := make([]byte, 16)
	for i := range key {
		key[i] = byte(i)
	}

	cases := []struct{ netIdx, appIdx uint16 }{
		{0x000, 0x000},
		{0x000, 0x0abc},
		{0x123, 0x456},
		{0xfff, 0xfff},
	}

	for _, tc := range cases {
		pdu := configAppKeyAddPDU(tc.netIdx, tc.appIdx, key)
		if len(pdu) != 20 {
			t.Fatalf("PDU 长度 = %d, want 20", len(pdu))
		}
		if pdu[0] != 0x00 {
			t.Fatalf("opcode = 0x%02x, want 0x00 (Config AppKey Add)", pdu[0])
		}
		// pkt 指向 opcode 之后的参数区。
		pkt := pdu[1:]
		gotNet := binary.LittleEndian.Uint16(pkt) & 0xfff
		gotApp := binary.LittleEndian.Uint16(pkt[1:3]) >> 4
		if gotNet != tc.netIdx {
			t.Errorf("解出的 NetKeyIndex = 0x%03X, want 0x%03X", gotNet, tc.netIdx)
		}
		if gotApp != tc.appIdx {
			t.Errorf("解出的 AppKeyIndex = 0x%03X, want 0x%03X", gotApp, tc.appIdx)
		}
		if !bytes.Equal(pkt[3:19], key) {
			t.Errorf("密钥未原样写入 PDU")
		}
	}
}

// TestMeshManagedObjectsShape 校验 ObjectManager 返回值结构。
func TestMeshManagedObjectsShape(t *testing.T) {
	objs := meshManagedObjects(defaultMeshModels(), 0)

	app, ok := objs[meshAppRoot]
	if !ok {
		t.Fatalf("缺少应用根对象 %s", meshAppRoot)
	}
	appProps, ok := app[meshApplicationIface]
	if !ok {
		t.Fatalf("%s 上缺少 %s", meshAppRoot, meshApplicationIface)
	}
	for _, key := range []string{"CompanyID", "ProductID", "VersionID", "CRPL"} {
		if _, ok := appProps[key]; !ok {
			t.Errorf("Application1 缺少属性 %s", key)
		}
	}

	ele, ok := objs[meshPrimaryElement]
	if !ok {
		t.Fatalf("缺少元素对象 %s", meshPrimaryElement)
	}
	eleProps, ok := ele[meshElementIface]
	if !ok {
		t.Fatalf("%s 上缺少 %s", meshPrimaryElement, meshElementIface)
	}
	if _, ok := eleProps["VendorModels"]; !ok {
		t.Error("GetManagedObjects 里的 Element1 缺少 VendorModels")
	}
}

// TestMeshCallErrorMapping 校验 D-Bus 错误到中文提示的映射。
func TestMeshCallErrorMapping(t *testing.T) {
	cases := []struct {
		name    string
		op      string
		err     error
		unicast uint16
		want    []string
	}{
		{
			name:    "导入被拒绝",
			op:      "导入网络",
			err:     dbus.Error{Name: "org.bluez.mesh.Error.Failed", Body: []interface{}{"Import failed"}},
			unicast: 0x7e88,
			want:    []string{"导入网络失败", "0x7E88", "拒绝导入", "org.bluez.mesh.Error.Failed"},
		},
		{
			name: "AppKey 未导入",
			op:   "发送 Generic OnOff",
			err:  dbus.Error{Name: "org.bluez.mesh.Error.InvalidArgs", Body: []interface{}{"Key not found"}},
			want: []string{"发送 Generic OnOff 失败", "AppKey", "InvalidArgs"},
		},
		{
			name: "节点被占用",
			op:   "附着节点",
			err:  dbus.Error{Name: "org.bluez.mesh.Error.NotAuthorized", Body: []interface{}{}},
			want: []string{"附着节点失败", "附着", "NotAuthorized"},
		},
		{
			name: "token 无效",
			op:   "附着节点",
			err:  dbus.Error{Name: "org.bluez.mesh.Error.NotFound", Body: []interface{}{"Attach failed"}},
			want: []string{"token", "NotFound"},
		},
		{
			name: "非 D-Bus 错误",
			op:   "发送 Generic OnOff",
			err:  errors.New("connection closed"),
			want: []string{"发送 Generic OnOff 失败", "connection closed"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := meshCallError(tc.op, tc.err, tc.unicast)
			if msg == nil {
				t.Fatal("期望返回错误，实际为 nil")
			}
			for _, want := range tc.want {
				if !strings.Contains(msg.Error(), want) {
					t.Errorf("错误信息缺少 %q：%s", want, msg.Error())
				}
			}
		})
	}

	if err := meshCallError("导入网络", nil, 0); err != nil {
		t.Errorf("nil 错误应返回 nil，实际 %v", err)
	}
}

// TestImportNetworkValidatesInput 校验参数在触达 D-Bus 之前就被拦住。
func TestImportNetworkValidatesInput(t *testing.T) {
	key := make([]byte, 16)

	cases := []struct {
		name    string
		netKey  []byte
		appKey  []byte
		unicast uint16
		want    string
	}{
		{"NetKey 长度", make([]byte, 15), key, 0x7e88, "NetKey 必须为 16 字节"},
		{"AppKey 长度", key, make([]byte, 17), 0x7e88, "AppKey 必须为 16 字节"},
		{"unicast 为 0", key, key, 0, "非法"},
		{"unicast 越界", key, key, 0x8000, "非法"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := &BlueZMesh{}
			err := m.ImportNetwork(tc.netKey, tc.appKey, 0, tc.unicast)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ImportNetwork() = %v, 期望包含 %q", err, tc.want)
			}
		})
	}
}

// TestImportNetworkWithoutConnection 确保未 Open 的客户端不会 panic。
func TestImportNetworkWithoutConnection(t *testing.T) {
	m := &BlueZMesh{}
	err := m.ImportNetwork(make([]byte, 16), make([]byte, 16), 0, 0x7e88)
	if err == nil || !strings.Contains(err.Error(), "未打开或已关闭") {
		t.Fatalf("ImportNetwork() = %v, 期望提示客户端未打开", err)
	}
}

// TestSetOnOffGuards 校验未导入网络 / 非法目标地址的短路行为。
func TestSetOnOffGuards(t *testing.T) {
	m := &BlueZMesh{}
	if err := m.SetOnOff(0x0005, true); err == nil || !strings.Contains(err.Error(), "尚未导入网络") {
		t.Fatalf("未导入时 SetOnOff() = %v, 期望提示先导入", err)
	}
	if err := m.SetOnOff(0, true); err == nil || !strings.Contains(err.Error(), "目标地址") {
		t.Fatalf("dst=0 时 SetOnOff() = %v, 期望提示地址非法", err)
	}
}

// TestMeshStateRoundTrip 校验可选状态文件里 UUID 与 token 的读写。
func TestMeshStateRoundTrip(t *testing.T) {
	path := t.TempDir() + "/mesh-state.json"
	t.Setenv(meshStateEnv, path)

	m := &BlueZMesh{token: 0x1122334455667788, deviceUUID: [16]byte{1, 2, 3}}
	if _, ok := loadMeshState(); ok {
		t.Fatal("状态文件不存在时 loadMeshState 应返回 false")
	}

	m.saveToken()
	state, ok := loadMeshState()
	if !ok {
		t.Fatal("saveToken 之后 loadMeshState 应返回 true")
	}
	if state.token != m.token {
		t.Fatalf("token 往返后为 0x%x, want 0x%x", state.token, m.token)
	}
	if state.uuid != m.deviceUUID {
		t.Fatalf("uuid 往返后为 %x, want %x", state.uuid, m.deviceUUID)
	}

	// 非法 UUID 必须被忽略，避免把节点的另一半（token）用到别的 UUID 上。
	raw := []byte(`{"uuid":"deadbeef","token":1}`)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadMeshState(); ok {
		t.Fatal("UUID 非法时不应复用 token")
	}
}

// TestBlueZMeshIntegration 是需要真实 bluetooth-meshd 的集成测试。
//
// 运行方式（在树莓派上，以普通用户 pi 即可）：
//
//	PI_PANEL_MESH_IT=1 PI_PANEL_MESH_IT_UNICAST=0x7e88 go test ./internal/xiaomi/ -run TestBlueZMeshIntegration -v
//
// 测试会导入一个使用随机密钥的节点、发一帧 OnOff，然后调用 Leave 删除该节点；
// 随机密钥意味着真实设备无法解密，网络里不会产生任何实际动作。
func TestBlueZMeshIntegration(t *testing.T) {
	if os.Getenv("PI_PANEL_MESH_IT") == "" {
		t.Skip("设置 PI_PANEL_MESH_IT=1 才能在装有 bluetooth-meshd 的机器上运行")
	}

	unicast := envUint16(t, "PI_PANEL_MESH_IT_UNICAST", 0x7e88)
	dst := envUint16(t, "PI_PANEL_MESH_IT_DST", unicast)

	netKey, appKey := randomKey(t), randomKey(t)

	m, err := OpenBlueZMesh()
	if err != nil {
		t.Fatalf("OpenBlueZMesh: %v", err)
	}

	// 无论导入在哪一步失败，只要 daemon 已经建过节点（token 非 0）就删掉，
	// 避免在 /var/lib/bluetooth-mesh 里留下孤儿节点。
	t.Cleanup(func() {
		if m.token != 0 {
			if err := m.leave(); err != nil {
				t.Logf("清理测试节点失败，请手动 Leave：%v", err)
			} else {
				t.Logf("已删除测试节点（token=0x%016x）", m.token)
			}
		}
		if err := m.Close(); err != nil {
			t.Logf("Close: %v", err)
		}
	})

	if err := m.ImportNetwork(netKey, appKey, 0, unicast); err != nil {
		t.Fatalf("ImportNetwork(unicast=0x%04X): %v", unicast, err)
	}
	t.Logf("导入成功：node=%s token=0x%016x", m.nodePath, m.token)

	if err := m.ImportNetwork(netKey, appKey, 0, unicast); err == nil {
		t.Error("重复调用 ImportNetwork 应返回错误")
	}

	before, err := m.sequenceNumber()
	if err != nil {
		t.Fatalf("读取 SequenceNumber: %v", err)
	}

	if err := m.SetOnOff(dst, true); err != nil {
		t.Fatalf("SetOnOff(dst=0x%04X): %v", dst, err)
	}
	if err := m.SetOnOff(dst, false); err != nil {
		t.Fatalf("SetOnOff(dst=0x%04X): %v", dst, err)
	}

	after, err := m.sequenceNumber()
	if err != nil {
		t.Fatalf("读取 SequenceNumber: %v", err)
	}
	if after <= before {
		t.Fatalf("SequenceNumber 未增长（%d -> %d），消息可能没有真正发出", before, after)
	}
	t.Logf("Send 成功：SequenceNumber %d -> %d，dst=0x%04X", before, after, dst)
}

// TestBlueZMeshStateReuse 验证进程重启后复用同一节点（状态文件里的 token）。
//
// 运行方式：
//
//	PI_PANEL_MESH_IT_REUSE=1 PI_PANEL_MESH_IT_UNICAST=0x7e88 go test ./internal/xiaomi/ -run TestBlueZMeshStateReuse -v
func TestBlueZMeshStateReuse(t *testing.T) {
	if os.Getenv("PI_PANEL_MESH_IT_REUSE") == "" {
		t.Skip("设置 PI_PANEL_MESH_IT_REUSE=1 才能在装有 bluetooth-meshd 的机器上运行")
	}

	unicast := envUint16(t, "PI_PANEL_MESH_IT_UNICAST", 0x7e88)
	statePath := filepath.Join(t.TempDir(), "mesh-state.json")
	t.Setenv(meshStateEnv, statePath)

	netKey, appKey := randomKey(t), randomKey(t)

	// 第一次启动：Import 建节点并把 token 落到状态文件。
	first, err := OpenBlueZMesh()
	if err != nil {
		t.Fatalf("OpenBlueZMesh: %v", err)
	}
	if err := first.ImportNetwork(netKey, appKey, 0, unicast); err != nil {
		first.Close()
		t.Fatalf("首次 ImportNetwork: %v", err)
	}
	firstToken := first.token
	if _, err := os.Stat(statePath); err != nil {
		first.Close()
		t.Fatalf("状态文件未写入: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// 第二次启动：应直接 Attach 复用原节点，而不是再次 Import。
	second, err := OpenBlueZMesh()
	if err != nil {
		t.Fatalf("OpenBlueZMesh(2): %v", err)
	}
	t.Cleanup(func() {
		if second.token != 0 {
			if err := second.leave(); err != nil {
				t.Logf("清理测试节点失败，请手动 Leave：%v", err)
			}
		}
		if err := second.Close(); err != nil {
			t.Logf("Close(2): %v", err)
		}
	})

	if err := second.ImportNetwork(netKey, appKey, 0, unicast); err != nil {
		t.Fatalf("复用 ImportNetwork: %v", err)
	}
	if second.token != firstToken {
		t.Errorf("token 未复用：首次 0x%016x，复用后 0x%016x", firstToken, second.token)
	}
	if err := second.SetOnOff(unicast+1, true); err != nil {
		t.Fatalf("复用后 SetOnOff: %v", err)
	}
	t.Logf("复用成功：token=0x%016x，并已成功发送", second.token)
}

func envUint16(t *testing.T, key string, def uint16) uint16 {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.ParseUint(raw, 0, 16)
	if err != nil {
		t.Fatalf("环境变量 %s=%q 不是合法的 16 位数值: %v", key, raw, err)
	}
	return uint16(v)
}

func randomKey(t *testing.T) []byte {
	t.Helper()
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("生成随机密钥失败: %v", err)
	}
	return key
}

// TestNewMeshDeviceUUIDShape 校验生成的 UUID 满足 BlueZ 对标准 UUID 的要求。
func TestNewMeshDeviceUUIDShape(t *testing.T) {
	first := newMeshDeviceUUID()
	second := newMeshDeviceUUID()
	if first == second {
		t.Fatal("两次生成的 UUID 相同")
	}
	if first == [16]byte{} {
		t.Fatal("UUID 不能全为 0")
	}
	if version := first[6] >> 4; version != 4 {
		t.Fatalf("UUID 版本位为 %d, want 4", version)
	}
	if variant := first[8] & 0xc0; variant != 0x80 {
		t.Fatalf("UUID 变体位为 %#x, want 0x80", variant)
	}
}

// TestOnOffStatusDispatch 校验设备回报的 OnOff Status 会交给注册的回调。
func TestOnOffStatusDispatch(t *testing.T) {
	mesh := &BlueZMesh{}
	element := &meshElement{mesh: mesh}
	type report struct {
		unicast uint16
		on      bool
	}
	reports := make(chan report, 4)
	mesh.OnStatus(func(unicast uint16, on bool) {
		reports <- report{unicast: unicast, on: on}
	})

	cast := dbus.MakeVariant("")
	element.MessageReceived(0x0104, 0, cast, []byte{0x82, 0x04, 0x01})
	element.MessageReceived(0x0104, 0, cast, []byte{0x82, 0x04, 0x00})
	element.MessageReceived(0x0104, 0, cast, []byte{0x82, 0x02, 0x01, 0x00}) // Set 不是回报

	if got := <-reports; got.unicast != 0x0104 || !got.on {
		t.Fatalf("first report = %+v", got)
	}
	if got := <-reports; got.unicast != 0x0104 || got.on {
		t.Fatalf("second report = %+v", got)
	}
	select {
	case got := <-reports:
		t.Fatalf("unexpected extra report: %+v", got)
	default:
	}
}

func TestBuildOnOffGet(t *testing.T) {
	if got := BuildOnOffGet(); len(got) != 2 || got[0] != 0x82 || got[1] != 0x01 {
		t.Fatalf("BuildOnOffGet() = %v, want [0x82 0x01]", got)
	}
}

// TestConfigModelAppBindPDU 校验模型绑定报文的 opcode 与参数编码。
func TestConfigModelAppBindPDU(t *testing.T) {
	got := configModelAppBindPDU(0x0100, 0, meshModelGenOnOffCli)
	want := []byte{0x80, 0x3d, 0x00, 0x01, 0x00, 0x00, 0x05, 0x00}
	if string(got) != string(want) {
		t.Fatalf("configModelAppBindPDU() = % x, want % x", got, want)
	}
}
