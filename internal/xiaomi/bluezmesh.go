package xiaomi

// BlueZ Mesh D-Bus 客户端。
//
// 与 mesh_crypto.go 里的"原生"实现（自己加密 + 原始 HCI 广播）不同，这条路径把
// 加密、分段、重传、relay/proxy 全部交给系统上的 bluetooth-meshd（BlueZ 5.82），
// 本进程只负责通过 D-Bus 表达意图。因此：
//
//   - 不需要 CAP_NET_RAW / CAP_NET_ADMIN，普通用户即可运行；
//   - 需要 bluetooth-mesh.service 处于 active，且 /org/bluez/mesh 可访问。
//
// 关键流程（均已对照 BlueZ 5.82 源码 mesh/node.c、mesh/mesh.c 验证）：
//
//	Import(app, uuid, dev_key, net_key, net_idx, flags, iv_index, unicast)
//	  → 应用侧 Application1.JoinComplete(token)
//	  → Attach(app, token)                      得到 /org/bluez/mesh/node<uuid>
//	  → Management1.ImportSubnet(net_idx, net_key)
//	  → Management1.ImportAppKey(net_idx, app_idx, app_key)        写入 keyring
//	  → Management1.ImportRemoteNode(自身 unicast, 1, dev_key)      自身 device key
//	  → Node1.DevKeySend(element, dst=自身, remote=true, 0, {}, ConfigAppKeyAdd)
//	  → Node1.Send(element_path, dst, app_idx, {}, access_pdu)
//
// 该文件刻意集中了三个 BlueZ 侧的坑（详见各处注释）：
//  1. Element1 的 VendorModels 属性必须存在（空数组也要），否则 Attach 只会返回
//     笼统的 org.bluez.mesh.Error.Failed: "Attach failed"，且 daemon 默认日志无输出；
//  2. Models 的每个 options 字典只接受 Publish / Subscribe 两个键，出现其他键会让
//     Attach 直接失败；
//  3. Import 之后 Node1 对象并不存在，必须再 Attach 一次才能真正 Send；
//  4. BlueZ 5.82 的 Import 只把 NetKey 交给网络层，不会写 node 的 keyring 目录
//     （keyring_put_net_key 只出现在 CreateNetwork 分支）。因此紧接着调
//     ImportAppKey 必然得到 org.bluez.mesh.Error.DoesNotExist:
//     "Bound net key not found"，必须先用 ImportSubnet 把 NetKey 落到 keyring；
//  5. ImportAppKey 只写 keyring 文件，而 Send 查的是网络层的 appkey 表（由
//     appkey_key_add 填充），所以导完仍会 "Key not found"。必须在本地给自己投递
//     一条 Config AppKey Add：daemon 对 src==dst 的消息会直接投递给内部模型，
//     不经过空口，Config Server 处理后再由 appkey_key_add 写网络层与 node.json；
//  6. 上面这条回环消息不能用 remote=false 发送——daemon 的 dev_key_send_call 显式
//     拒绝"本地地址 + remote=false"，必须先用 ImportRemoteNode 把自己的 unicast
//     注册成设备密钥条目，再以 remote=true 发送（与 CreateNetwork 内部
//     keyring_put_remote_dev_key(self) 的做法一致）。

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

const (
	meshServiceName = "org.bluez.mesh"
	meshNetworkPath = dbus.ObjectPath("/org/bluez/mesh")

	meshNetworkIface = "org.bluez.mesh.Network1"
	meshNodeIface    = "org.bluez.mesh.Node1"
	meshMgmtIface    = "org.bluez.mesh.Management1"

	meshApplicationIface = "org.bluez.mesh.Application1"
	meshElementIface     = "org.bluez.mesh.Element1"

	// meshAppRoot 是本进程在 D-Bus 上暴露的应用根路径。
	meshAppRoot        = dbus.ObjectPath("/com/linuxsuren/pi_panel/mesh")
	meshPrimaryElement = dbus.ObjectPath("/com/linuxsuren/pi_panel/mesh/ele00")

	// 米家导出的 NetKey 固定在子网 0，AppKey 固定在索引 0。
	meshPrimaryNetIndex = uint16(0x000)
	meshPrimaryAppIndex = uint16(0x000)

	// meshCompanyID 只出现在本地节点的组合数据里，沿用 BlueZ 样例值 0x05F1
	// （BlueZ meshctl 同样使用该值），不影响与米家设备的互通。
	meshCompanyID = uint16(0x05F1)
	meshProductID = uint16(0x0002)
	meshVersionID = uint16(0x0001)
	meshCRPL      = uint16(0x7FFF)

	// meshJoinTimeout 等待 daemon 回调 JoinComplete 的上限。
	meshJoinTimeout = 10 * time.Second

	// meshStateEnv 指定可选的状态文件，用于进程重启后复用同一节点。
	meshStateEnv = "PI_PANEL_MESH_STATE"
)

// SIG 模型 ID。
const (
	meshModelConfigServer = uint16(0x0000)
	meshModelConfigClient = uint16(0x0001)
	meshModelGenOnOffSrv  = uint16(0x0004)
	meshModelGenOnOffCli  = uint16(0x0005)
)

// meshDeviceUUID 曾是一个固定常量。Import 以 UUID 为唯一键，两个安装如果共用
// UUID，第二个安装只会拿到 AlreadyExists，且没有 token 就无法附着，只能让管理员
// 手工清理 daemon 的节点目录。
//
// 现在改成"每次安装随机生成并和 token 一起写进状态文件"：同一个安装重启后 UUID
// 不变、直接 Attach；不同安装互不冲突；状态文件丢失时获得新 UUID 重新 Import，
// 不会再被旧 UUID 的孤儿节点卡死。
func newMeshDeviceUUID() [16]byte {
	var uuid [16]byte
	var zero [16]byte
	for {
		if _, err := rand.Read(uuid[:]); err != nil {
			// 取不到随机数时退化为时间值：同一进程内仍然唯一即可。
			now := uint64(time.Now().UnixNano())
			for i := 0; i < 8; i++ {
				uuid[i] = byte(now >> (8 * i))
			}
		}
		if uuid == zero {
			continue
		}
		// BlueZ 要求标准的 UUID 形态，随机字节会被直接拒绝
		// （org.bluez.mesh.Error.InvalidArgs: Bad device UUID）：
		// 版本位固定为 4，变体位固定为 RFC 4122。
		uuid[6] = (uuid[6] & 0x0f) | 0x40
		uuid[8] = (uuid[8] & 0x3f) | 0x80
		return uuid
	}
}

// meshModel 是 Element1.Models 里的一项：a(qa{sv})。
type meshModel struct {
	ID      uint16
	Options map[string]dbus.Variant
}

// meshVendorModel 是 Element1.VendorModels 里的一项：a(qqa{sv})。
type meshVendorModel struct {
	Vendor  uint16
	ID      uint16
	Options map[string]dbus.Variant
}

// meshModelConfig 是 Attach 返回值里的模型配置：a(qa{sv})。
type meshModelConfig struct {
	ModelID uint16
	Config  map[string]dbus.Variant
}

// meshElementConfig 是 Attach 返回值里的一项元素配置：a(ya(qa{sv}))。
type meshElementConfig struct {
	ElementIndex byte
	Models       []meshModelConfig
}

// BlueZMesh 是一个通过 bluetooth-meshd 控制米家 Mesh 网络的客户端。
//
// 一个 mesh 节点同一时刻只能被一个 D-Bus 连接附着（daemon 侧按 sender 校验），
// 因此 BlueZMesh 应作为长生命周期对象持有，不要每次发消息都 Open/Close。
type BlueZMesh struct {
	conn *dbus.Conn
	app  *meshApplication
	ele  *meshElement

	mu         sync.Mutex
	imported   bool
	closed     bool
	token      uint64
	deviceUUID [16]byte
	// statusHandler 由上层（server）注册，用来把设备回报的 OnOff Status
	// 写回持久化状态。
	statusHandler func(unicast uint16, on bool)
	unicast       uint16
	devKey        []byte
	nodePath      dbus.ObjectPath
	elementPath   dbus.ObjectPath
	tid           uint32
}

// meshApplication 实现 org.bluez.mesh.Application1 与 ObjectManager。
type meshApplication struct {
	joinCh chan meshJoinResult
	models []meshModel
	index  byte
}

type meshJoinResult struct {
	token  uint64
	reason string
}

// meshElement 实现 org.bluez.mesh.Element1。
type meshElement struct {
	index  byte
	models []meshModel
	// mesh 指回所属客户端，用来把 org.bluez.mesh.Element1.MessageReceived
	// 收到的 OnOff Status 送回节点状态处理。
	mesh *BlueZMesh
}

// OpenBlueZMesh 连接系统 D-Bus 并注册 mesh 应用（Application1 + Element1）。
//
// 这里使用私有总线连接而不是 dbus.SystemBus()：mesh 节点的生命周期绑定在连接上，
// Close 时关闭私有连接即可让 daemon 释放节点，同时不会影响进程内其他 D-Bus 使用者。
func OpenBlueZMesh() (*BlueZMesh, error) {
	conn, err := dbus.SystemBusPrivate()
	if err != nil {
		return nil, fmt.Errorf("连接系统 D-Bus 失败（需要 bluetooth-mesh.service 运行）: %w", err)
	}
	if err := conn.Auth(nil); err != nil {
		conn.Close()
		return nil, fmt.Errorf("D-Bus 认证失败: %w", err)
	}
	if err := conn.Hello(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("D-Bus Hello 失败: %w", err)
	}

	models := defaultMeshModels()
	m := &BlueZMesh{
		conn:        conn,
		app:         &meshApplication{joinCh: make(chan meshJoinResult, 1), models: models, index: 0},
		ele:         &meshElement{index: 0, models: models},
		elementPath: meshPrimaryElement,
		deviceUUID:  newMeshDeviceUUID(),
		tid:         uint32(time.Now().UnixNano() & 0xff),
	}
	// 状态文件里的 UUID 与 token 必须成对复用；旧版本写入的固定 UUID 同样适用。
	if state, ok := loadMeshState(); ok {
		m.deviceUUID = state.uuid
		m.token = state.token
	}
	m.ele.mesh = m
	if err := m.exportApplication(); err != nil {
		conn.Close()
		return nil, err
	}
	return m, nil
}

// defaultMeshModels 是本地面板元素上声明的 SIG 模型。
//
// 声明 Gen OnOff Server/Client 只为将来能接收状态回执；发送路径本身不依赖模型。
// 注意：options 里只能出现 Publish / Subscribe，其他键会让 Attach 失败。
func defaultMeshModels() []meshModel {
	return []meshModel{
		{ID: meshModelConfigServer, Options: map[string]dbus.Variant{}},
		{ID: meshModelConfigClient, Options: map[string]dbus.Variant{}},
		{ID: meshModelGenOnOffSrv, Options: map[string]dbus.Variant{
			"Publish":   dbus.MakeVariant(true),
			"Subscribe": dbus.MakeVariant(true),
		}},
		{ID: meshModelGenOnOffCli, Options: map[string]dbus.Variant{
			"Publish":   dbus.MakeVariant(true),
			"Subscribe": dbus.MakeVariant(true),
		}},
	}
}

// meshElementProperties 返回 Element1 需要对外暴露的属性。
//
// VendorModels 必须存在——即使为空数组。BlueZ 5.82 的 get_element_properties()
// 以 `if (!idx || !mods || !vendor_mods) goto fail;` 作为校验条件，缺一项就
// 只回 "Attach failed"，不给任何原因。
func meshElementProperties(index byte, models []meshModel) map[string]dbus.Variant {
	return map[string]dbus.Variant{
		"Index":        dbus.MakeVariant(index),
		"Models":       dbus.MakeVariant(models),
		"VendorModels": dbus.MakeVariant([]meshVendorModel{}),
	}
}

// meshApplicationProperties 返回 Application1 的属性。
func meshApplicationProperties() map[string]dbus.Variant {
	return map[string]dbus.Variant{
		"CompanyID": dbus.MakeVariant(meshCompanyID),
		"ProductID": dbus.MakeVariant(meshProductID),
		"VersionID": dbus.MakeVariant(meshVersionID),
		"CRPL":      dbus.MakeVariant(meshCRPL),
	}
}

// meshManagedObjects 构造 ObjectManager.GetManagedObjects 的返回值。
func meshManagedObjects(models []meshModel, index byte) map[dbus.ObjectPath]map[string]map[string]dbus.Variant {
	return map[dbus.ObjectPath]map[string]map[string]dbus.Variant{
		meshAppRoot: {
			meshApplicationIface: meshApplicationProperties(),
		},
		meshPrimaryElement: {
			meshElementIface: meshElementProperties(index, models),
		},
	}
}

// exportApplication 在私有连接上导出 ObjectManager / Application1 / Element1。
func (m *BlueZMesh) exportApplication() error {
	if err := m.conn.Export(m.app, meshAppRoot, "org.freedesktop.DBus.ObjectManager"); err != nil {
		return fmt.Errorf("导出 ObjectManager 失败: %w", err)
	}
	if err := m.conn.Export(m.app, meshAppRoot, meshApplicationIface); err != nil {
		return fmt.Errorf("导出 Application1 失败: %w", err)
	}
	if _, err := prop.Export(m.conn, meshAppRoot, map[string]map[string]*prop.Prop{
		meshApplicationIface: {
			"CompanyID": {Value: meshCompanyID, Writable: false, Emit: prop.EmitFalse},
			"ProductID": {Value: meshProductID, Writable: false, Emit: prop.EmitFalse},
			"VersionID": {Value: meshVersionID, Writable: false, Emit: prop.EmitFalse},
			"CRPL":      {Value: meshCRPL, Writable: false, Emit: prop.EmitFalse},
		},
	}); err != nil {
		return fmt.Errorf("导出 Application1 属性失败: %w", err)
	}
	if err := m.conn.Export(m.ele, meshPrimaryElement, meshElementIface); err != nil {
		return fmt.Errorf("导出 Element1 失败: %w", err)
	}
	if _, err := prop.Export(m.conn, meshPrimaryElement, map[string]map[string]*prop.Prop{
		meshElementIface: {
			"Index":        {Value: m.ele.index, Writable: false, Emit: prop.EmitFalse},
			"Models":       {Value: m.ele.models, Writable: false, Emit: prop.EmitFalse},
			"VendorModels": {Value: []meshVendorModel{}, Writable: false, Emit: prop.EmitFalse},
		},
	}); err != nil {
		return fmt.Errorf("导出 Element1 属性失败: %w", err)
	}
	return nil
}

// GetManagedObjects 实现 org.freedesktop.DBus.ObjectManager。
//
// daemon 在 Import/Join/Attach/CreateNetwork 时通过它一次性取走整个应用树，
// 因此这里的返回值必须与 prop.Export 导出的属性保持一致。
func (a *meshApplication) GetManagedObjects() (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, *dbus.Error) {
	return meshManagedObjects(a.models, a.index), nil
}

// JoinComplete 由 daemon 在 Import/Join/CreateNetwork 成功后调用。
//
// 注意 BlueZ 用 l_get_be64() 把 token 放上总线，字节序与 godbus 的解释可能不一致，
// 因此这里按收到的原值保存，Attach 时若 NotFound 再用字节翻转后的值重试。
func (a *meshApplication) JoinComplete(token uint64) *dbus.Error {
	select {
	case a.joinCh <- meshJoinResult{token: token}:
	default:
	}
	return nil
}

// JoinFailed 由 daemon 在配网失败时调用。
func (a *meshApplication) JoinFailed(reason string) *dbus.Error {
	select {
	case a.joinCh <- meshJoinResult{reason: reason}:
	default:
	}
	return nil
}

// MessageReceived 由 daemon 在收到发给本节点模型的消息时调用。
//
// 设备对 Generic OnOff Set/Get 的回报（OnOff Status，opcode 0x8204）会从这里
// 进来：daemon 按元素地址投递，模型必须已绑定 AppKey，否则消息在 daemon 侧直接
// 丢弃（mesh/model.c 的 has_binding 检查）。
func (e *meshElement) MessageReceived(source uint16, keyIndex uint16, destination dbus.Variant, data []byte) *dbus.Error {
	if e.mesh != nil {
		e.mesh.handleAccessPDU(source, data)
	}
	return nil
}

// handleAccessPDU 解析设备回报的 OnOff Status 并交给上层。
func (m *BlueZMesh) handleAccessPDU(source uint16, data []byte) {
	// Generic OnOff Status: [0x82, 0x04, present_state, (target, remaining)]
	if len(data) < 3 || data[0] != 0x82 || data[1] != 0x04 {
		return
	}
	m.dispatchStatus(source, data[2]&0x01 == 1)
}

// OnStatus 注册设备状态回报回调。回调在 D-Bus 分发 goroutine 上执行，实现方
// 必须自行控制耗时。
func (m *BlueZMesh) OnStatus(handler func(unicast uint16, on bool)) {
	m.mu.Lock()
	m.statusHandler = handler
	m.mu.Unlock()
}

func (m *BlueZMesh) dispatchStatus(unicast uint16, on bool) {
	m.mu.Lock()
	handler := m.statusHandler
	m.mu.Unlock()
	if handler != nil {
		handler(unicast, on)
	}
}

// DevKeyMessageReceived 由 daemon 在收到设备密钥加密的消息时调用。
func (e *meshElement) DevKeyMessageReceived(source uint16, remote bool, netIndex uint16, data []byte) *dbus.Error {
	return nil
}

// UpdateModelConfiguration 由 daemon 在模型配置变化时调用（例如 AppKey 绑定）。
func (e *meshElement) UpdateModelConfiguration(modelID uint16, config map[string]dbus.Variant) *dbus.Error {
	return nil
}

// ImportNetwork 导入外部生成的 NetKey/AppKey。
//
// 米家云导出的网络密钥可以直接用：BlueZ 的 Import 方法就是"基于外部生成的节点
// 配置创建本地节点"，不要求先 CreateNetwork 或 Join。导入完成后本进程会立刻
// 附着到该节点，并确保 AppKey 已在密钥库中。
//
// unicast 是本节点在网络中的主地址，必须落在 unicast 区间（0x0001-0x7FFF）。
//
// 注意：daemon 给每个本地节点各自维护一张 mesh_net，地址重叠**不会**被 Import
// 检测出来（实测同一 unicast 可重复导入），因此调用方必须自己避开已被占用的地址，
// 例如米家网关通常占用 0x0001，面板节点建议取 0x0100 以上。
func (m *BlueZMesh) ImportNetwork(netKey, appKey []byte, ivIndex uint32, unicast uint16) error {
	if len(netKey) != 16 {
		return errors.New("NetKey 必须为 16 字节")
	}
	if len(appKey) != 16 {
		return errors.New("AppKey 必须为 16 字节")
	}
	if unicast == 0 || unicast > 0x7fff {
		return fmt.Errorf("unicast 地址 0x%04X 非法，必须落在 0x0001-0x7FFF", unicast)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.conn == nil {
		return errors.New("BlueZ Mesh 客户端未打开或已关闭")
	}
	if m.imported {
		return errors.New("网络已导入，请直接调用 SetOnOff")
	}

	// 复用已持有的 token：既覆盖进程内失败重试，也覆盖重启后状态文件里的 token。
	if m.token != 0 {
		if err := m.attachLocked(m.token); err != nil {
			// token 已失效（节点被 Leave 掉），清空后走 Import 重建。
			m.token = 0
		}
	}
	if m.token == 0 {
		if err := m.importNodeLocked(netKey, ivIndex, unicast); err != nil {
			return err
		}
	}

	m.unicast = unicast
	if len(m.devKey) != 16 {
		// 复用已有节点时拿不到它持久化的 device key；回环用的条目重新生成
		// 并注册即可，它只影响"自己发给自己"的配置消息。
		devKey := make([]byte, 16)
		if _, err := rand.Read(devKey); err != nil {
			return fmt.Errorf("生成 Device Key 失败: %w", err)
		}
		m.devKey = devKey
	}

	// 只有全部成功才标记已导入：失败时保留 token，调用方可以改参数重试。
	if err := m.ensureKeysLocked(netKey, appKey); err != nil {
		return err
	}
	m.imported = true
	m.saveToken()
	return nil
}

// importNodeLocked 调用 Network1.Import，等待 JoinComplete，然后附着节点。
func (m *BlueZMesh) importNodeLocked(netKey []byte, ivIndex uint32, unicast uint16) error {
	// dev_key 只用于本节点与配网器之间的配置消息，自行生成即可。
	devKey := make([]byte, 16)
	if _, err := rand.Read(devKey); err != nil {
		return fmt.Errorf("生成 Device Key 失败: %w", err)
	}
	m.devKey = devKey

	nwk := m.conn.Object(meshServiceName, meshNetworkPath)
	call := nwk.Call(meshNetworkIface+".Import", 0,
		meshAppRoot, m.deviceUUID[:], devKey, netKey,
		meshPrimaryNetIndex, map[string]dbus.Variant{}, ivIndex, unicast)
	if call.Err != nil {
		return meshCallError("导入网络", call.Err, unicast)
	}

	select {
	case res := <-m.app.joinCh:
		if res.reason != "" {
			return fmt.Errorf("导入网络失败：BlueZ 回调 JoinFailed(%s)", res.reason)
		}
		m.token = res.token
	case <-time.After(meshJoinTimeout):
		return fmt.Errorf("导入网络超时：%s 内未收到 BlueZ 的 JoinComplete 回调", meshJoinTimeout)
	}

	if err := m.attachLocked(m.token); err != nil {
		return err
	}
	// 节点一旦创建成功就立即落盘 token：后续导入密钥失败也能在下次附着而非重建。
	m.saveToken()
	return nil
}

// attachLocked 调用 Network1.Attach 附着节点，必要时对 token 做字节序回退。
func (m *BlueZMesh) attachLocked(token uint64) error {
	err := m.attachOnce(token)
	if err == nil {
		return nil
	}
	// BlueZ 用 l_get_be64() 传输 token；若两端字节序解释不一致，翻转后即可命中。
	swapped := bits.ReverseBytes64(token)
	if swapped == token {
		return err
	}
	if errSwap := m.attachOnce(swapped); errSwap == nil {
		m.token = swapped
		return nil
	}
	return err
}

func (m *BlueZMesh) attachOnce(token uint64) error {
	nwk := m.conn.Object(meshServiceName, meshNetworkPath)
	var node dbus.ObjectPath
	var cfg []meshElementConfig
	call := nwk.Call(meshNetworkIface+".Attach", 0, meshAppRoot, token)
	if call.Err != nil {
		return meshCallError("附着节点", call.Err, 0)
	}
	if err := call.Store(&node, &cfg); err != nil {
		return fmt.Errorf("解析 Attach 返回值失败: %w", err)
	}
	if node == "" {
		return errors.New("附着节点失败：BlueZ 未返回节点对象路径")
	}
	m.nodePath = node
	return nil
}

// ensureKeysLocked 把 NetKey 与 AppKey 都落到节点的 keyring。
//
// 顺序不能颠倒：ImportAppKey 会先查 keyring 里的 NetKey，找不到就回
// DoesNotExist "Bound net key not found"，而 Import 本身并不会写这份 keyring。
func (m *BlueZMesh) ensureKeysLocked(netKey, appKey []byte) error {
	if err := m.ensureSubnetLocked(netKey); err != nil {
		return err
	}
	if err := m.ensureAppKeyLocked(appKey); err != nil {
		return err
	}
	if err := m.ensureSelfDevKeyLocked(); err != nil {
		return err
	}
	if err := m.activateAppKeyLocked(appKey); err != nil {
		return err
	}
	return m.ensureModelBindingLocked()
}

// ensureModelBindingLocked 把 AppKey 绑定到本地 Gen OnOff Client 模型。
//
// AppKey 进了网络层不等于模型能收消息：BlueZ 在 mesh/model.c 里用
// has_binding() 过滤，没有绑定的模型收不到任何 AppKey 加密的报文（包括设备对
// Set/Get 的 OnOff Status）。绑定同样通过给自己投递 Config Model App Bind
// （opcode 0x803D，SIG 模型 ID 0x0005）完成，结果写入 node.json，重启后仍然有效。
func (m *BlueZMesh) ensureModelBindingLocked() error {
	if m.unicast == 0 || m.nodePath == "" {
		return errors.New("尚未附着节点，无法绑定模型")
	}
	pdu := configModelAppBindPDU(m.unicast, meshPrimaryAppIndex, meshModelGenOnOffCli)
	err := m.conn.Object(meshServiceName, m.nodePath).
		Call(meshNodeIface+".DevKeySend", 0,
			m.elementPath, m.unicast, true, meshPrimaryNetIndex,
			map[string]dbus.Variant{}, pdu).Err
	if err != nil {
		return meshCallError("绑定 AppKey 到模型", err, 0)
	}
	return nil
}

// configModelAppBindPDU 构造 Config Model App Bind 的 Access 层 PDU。
//
// 参数布局与 BlueZ cfgmod-server.c 的 model_app_bind() 一致：
//
//	octet0..1  opcode 0x803D（>=0x8000 的 access opcode 按大端两字节编码）
//	octet2..3  Element Address（LE）
//	octet4..5  AppKey Index（LE）
//	octet6..7  SIG Model ID（LE）
func configModelAppBindPDU(elementAddr, appIndex, modelID uint16) []byte {
	pdu := make([]byte, 8)
	binary.BigEndian.PutUint16(pdu[0:], 0x803d)
	binary.LittleEndian.PutUint16(pdu[2:], elementAddr)
	binary.LittleEndian.PutUint16(pdu[4:], appIndex)
	binary.LittleEndian.PutUint16(pdu[6:], modelID)
	return pdu
}

// ensureSelfDevKeyLocked 把本节点自己的 unicast 注册成"远端"设备密钥条目。
//
// daemon 的 DevKeySend 在 remote=false 且目标为本地地址时直接返回 InvalidArguments
// （node.c: "Loopbacks to local servers must use *remote* addressing"），而 remote=true
// 需要按目标地址查设备密钥，所以必须先用 ImportRemoteNode 建好这条记录。
func (m *BlueZMesh) ensureSelfDevKeyLocked() error {
	if m.unicast == 0 || len(m.devKey) != 16 {
		return errors.New("缺少本地 unicast 或 Device Key，无法注册回环设备密钥")
	}
	err := m.conn.Object(meshServiceName, m.nodePath).
		Call(meshMgmtIface+".ImportRemoteNode", 0,
			m.unicast, uint8(1), m.devKey).Err
	if err != nil {
		return meshCallError("注册本地设备密钥", err, 0)
	}
	return nil
}

// activateAppKeyLocked 通过给自己投递 Config AppKey Add 把 AppKey 装载进网络层。
//
// ImportAppKey 只写 keyring 文件，而 Node1.Send 走的是 mesh_net 里的 appkey 表
// （只由 appkey_key_add 填充）。这里发送一条设备密钥加密的 Config AppKey Add
// 到自身 unicast：mesh_net_app_send 对 src==dst 会先本地投递给内部模型再直接返回，
// 因此不会有任何空口流量，本地 Config Server 处理后 appkey_key_add 会把密钥
// 同时写入网络层和 node.json（重启后仍然有效）。
func (m *BlueZMesh) activateAppKeyLocked(appKey []byte) error {
	if m.unicast == 0 {
		return errors.New("尚未记录本地 unicast 地址，无法激活 AppKey")
	}
	pdu := configAppKeyAddPDU(meshPrimaryNetIndex, meshPrimaryAppIndex, appKey)
	err := m.conn.Object(meshServiceName, m.nodePath).
		Call(meshNodeIface+".DevKeySend", 0,
			m.elementPath, m.unicast, true, meshPrimaryNetIndex,
			map[string]dbus.Variant{}, pdu).Err
	if err != nil {
		return meshCallError("激活 AppKey", err, 0)
	}
	return nil
}

// ensureSubnetLocked 调用 Management1.ImportSubnet 把 NetKey 写入 keyring。
func (m *BlueZMesh) ensureSubnetLocked(netKey []byte) error {
	if m.nodePath == "" {
		return errors.New("尚未附着节点，无法导入 NetKey")
	}
	err := m.conn.Object(meshServiceName, m.nodePath).
		Call(meshMgmtIface+".ImportSubnet", 0, meshPrimaryNetIndex, netKey).Err
	if err == nil {
		return nil
	}
	// 同值重复导入时 daemon 直接返回成功，所以 AlreadyExists 一定意味着
	// 本地该子网已经存了另一把 NetKey。
	if isMeshError(err, "AlreadyExists") {
		return errors.New("导入子网失败：本地子网 0x000 已存在不同的 NetKey，请先 Leave 旧节点")
	}
	return meshCallError("导入子网", err, 0)
}

// ensureAppKeyLocked 确保 AppKey 已导入密钥库（重复导入视为成功）。
func (m *BlueZMesh) ensureAppKeyLocked(appKey []byte) error {
	if m.nodePath == "" {
		return errors.New("尚未附着节点，无法导入 AppKey")
	}
	err := m.conn.Object(meshServiceName, m.nodePath).
		Call(meshMgmtIface+".ImportAppKey", 0,
			meshPrimaryNetIndex, meshPrimaryAppIndex, appKey).Err
	if err == nil {
		return nil
	}
	if isMeshError(err, "AlreadyExists") {
		return nil
	}
	return meshCallError("导入 AppKey", err, 0)
}

// configAppKeyAddPDU 构造 Config AppKey Add 的 Access 层 PDU（20 字节）。
//
// 参数布局与 BlueZ 的 add_appkey_call/cfgmod-server 完全一致：
//
//	octet0      NetKeyIndex[7:0]
//	octet1      NetKeyIndex[11:8] | AppKeyIndex[3:0] << 4
//	octet2      AppKeyIndex[11:4]
//	octet3..18  AppKey
func configAppKeyAddPDU(netIndex, appIndex uint16, appKey []byte) []byte {
	pdu := make([]byte, 4+16)
	pdu[0] = 0x00 // Config AppKey Add
	pdu[1] = byte(netIndex & 0xff)
	pdu[2] = byte((netIndex>>8)&0x0f) | byte((appIndex<<4)&0xf0)
	pdu[3] = byte(appIndex >> 4)
	copy(pdu[4:], appKey)
	return pdu
}

// SetOnOff 向 dst 发送 Generic OnOff Set。
//
// dst 是目标设备的主 unicast 地址（组地址也可）。key_index 传的是 AppKey 索引，
// daemon 据此从密钥库取密钥并自动选择对应的子网——不需要也不应该传 NetKey 索引。
func (m *BlueZMesh) SetOnOff(dst uint16, on bool) error {
	if dst == 0 {
		return errors.New("目标地址不能为 0")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("BlueZ Mesh 客户端已关闭")
	}
	if !m.imported || m.nodePath == "" {
		return errors.New("尚未导入网络，请先调用 ImportNetwork")
	}

	tid := byte(atomic.AddUint32(&m.tid, 1))
	data := BuildOnOffSet(on, tid)
	err := m.conn.Object(meshServiceName, m.nodePath).
		Call(meshNodeIface+".Send", 0, m.elementPath, dst, meshPrimaryAppIndex,
			map[string]dbus.Variant{}, data).Err
	if err != nil {
		return meshCallError("发送 Generic OnOff", err, 0)
	}
	return nil
}

// RequestStatus 向 dst 发送 Generic OnOff Get，设备的回报会从 OnStatus 回调出来。
func (m *BlueZMesh) RequestStatus(dst uint16) error {
	if dst == 0 {
		return errors.New("目标地址不能为 0")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("BlueZ Mesh 客户端已关闭")
	}
	if !m.imported || m.nodePath == "" {
		return errors.New("尚未导入网络，请先调用 ImportNetwork")
	}
	err := m.conn.Object(meshServiceName, m.nodePath).
		Call(meshNodeIface+".Send", 0, m.elementPath, dst, meshPrimaryAppIndex,
			map[string]dbus.Variant{}, BuildOnOffGet()).Err
	if err != nil {
		return meshCallError("查询 Generic OnOff", err, 0)
	}
	return nil
}

// Close 释放 D-Bus 连接。daemon 通过断连回调自动解除节点附着，不需要额外调用。
func (m *BlueZMesh) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	if m.conn == nil {
		return nil
	}
	err := m.conn.Close()
	m.conn = nil
	if err != nil {
		return fmt.Errorf("关闭 D-Bus 连接失败: %w", err)
	}
	return nil
}

// sequenceNumber 读取 daemon 侧的顺序号，仅用于验证消息确实发出（每条 +1）。
func (m *BlueZMesh) sequenceNumber() (uint32, error) {
	if m.nodePath == "" {
		return 0, errors.New("尚未附着节点")
	}
	var v dbus.Variant
	err := m.conn.Object(meshServiceName, m.nodePath).
		Call("org.freedesktop.DBus.Properties.Get", 0, meshNodeIface, "SequenceNumber").Store(&v)
	if err != nil {
		return 0, meshCallError("读取 SequenceNumber", err, 0)
	}
	seq, ok := v.Value().(uint32)
	if !ok {
		return 0, fmt.Errorf("读取 SequenceNumber 失败：返回值类型为 %T", v.Value())
	}
	return seq, nil
}

// leave 调用 Network1.Leave 删除本地节点配置（测试与清理用）。
func (m *BlueZMesh) leave() error {
	if m.token == 0 {
		return errors.New("没有可用的 token")
	}
	err := m.conn.Object(meshServiceName, meshNetworkPath).
		Call(meshNetworkIface+".Leave", 0, m.token).Err
	if err != nil {
		return meshCallError("删除节点", err, 0)
	}
	m.imported = false
	m.nodePath = ""
	return nil
}

// meshState 是状态文件的内容：安装级 UUID 与节点 token。
type meshState struct {
	UUID  string `json:"uuid"`
	Token uint64 `json:"token"`
}

type meshStateData struct {
	uuid  [16]byte
	token uint64
}

func loadMeshState() (meshStateData, bool) {
	path := strings.TrimSpace(os.Getenv(meshStateEnv))
	if path == "" {
		return meshStateData{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return meshStateData{}, false
	}
	var st meshState
	if err := json.Unmarshal(raw, &st); err != nil {
		return meshStateData{}, false
	}
	uuid, err := hex.DecodeString(st.UUID)
	if err != nil || len(uuid) != 16 || st.Token == 0 {
		return meshStateData{}, false
	}
	var state meshStateData
	copy(state.uuid[:], uuid)
	state.token = st.Token
	return state, true
}

func (m *BlueZMesh) saveToken() {
	path := strings.TrimSpace(os.Getenv(meshStateEnv))
	if path == "" || m.token == 0 {
		return
	}
	raw, err := json.Marshal(meshState{UUID: hex.EncodeToString(m.deviceUUID[:]), Token: m.token})
	if err != nil {
		return
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return
		}
	}
	// 状态文件里的 token 足以接管节点，按 0600 落盘。
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return
	}
}

// isMeshError 判断错误是否为指定的 BlueZ mesh 错误（如 AlreadyExists）。
func isMeshError(err error, name string) bool {
	var de dbus.Error
	if !errors.As(err, &de) {
		return false
	}
	return strings.HasSuffix(de.Name, "."+name)
}

// meshOpFailed 拼接"操作 + 失败"，在操作名以 ASCII 结尾时补一个空格，
// 让"发送 Generic OnOff 失败"这类混排文案读起来自然。
func meshOpFailed(op string) string {
	if op == "" {
		return "操作失败"
	}
	if last := op[len(op)-1]; last < 0x80 {
		return op + " 失败"
	}
	return op + "失败"
}

// meshCallError 把 D-Bus 错误翻译成可读的中文提示，同时保留 BlueZ 原始错误名。
func meshCallError(op string, err error, unicast uint16) error {
	if err == nil {
		return nil
	}
	var de dbus.Error
	if !errors.As(err, &de) {
		return fmt.Errorf("%s: %w", meshOpFailed(op), err)
	}

	detail := strings.TrimSpace(fmt.Sprint(de.Body...))
	name := strings.TrimPrefix(de.Name, "org.bluez.mesh.Error.")

	hint := ""
	switch name {
	case "NotFound":
		hint = "节点不存在或 token 无效"
	case "AlreadyExists":
		hint = "本地已存在同一 UUID 的节点；若它是之前没有持久化 token 留下的孤儿节点，需要在 /var/lib/bluetooth/mesh 下删除后重试"
	case "NotAuthorized":
		hint = "节点已被其他进程附着，或该连接不再持有节点"
	case "Busy":
		hint = "节点正忙，可能有未完成的配网/附着流程"
	case "InvalidArgs":
		switch {
		case strings.Contains(detail, "Key not found"):
			hint = "AppKey 不在密钥库中，请先调用 ImportAppKey"
		case strings.Contains(detail, "Element not found"):
			hint = "元素路径未被 daemon 识别，节点可能已 detach"
		default:
			hint = "参数被 BlueZ 拒绝"
		}
	case "Failed":
		if unicast != 0 {
			// 实测：BlueZ 用每个节点独立的 mesh_net 校验地址，跨节点重叠不会在这里报错，
			// 所以不能把 Failed 归因于地址冲突。
			hint = fmt.Sprintf("BlueZ 拒绝导入（unicast 0x%04X）：通常是 IV Index/密钥参数不被接受"+
				"或存储写入失败；地址与已有本地节点重叠时 BlueZ 不会报错，需自行避开", unicast)
		} else {
			hint = "BlueZ 内部处理失败"
		}
	}
	if hint == "" {
		hint = "BlueZ 返回错误"
	}
	if detail == "" {
		return fmt.Errorf("%s：%s（%s）", meshOpFailed(op), hint, de.Name)
	}
	return fmt.Errorf("%s：%s（%s: %s）", meshOpFailed(op), hint, de.Name, detail)
}
