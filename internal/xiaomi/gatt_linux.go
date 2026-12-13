//go:build linux

package xiaomi

// 小米 MIoT BLE 直连（GATT）客户端。
//
// 与 bluezmesh.go 走蓝牙 Mesh 广播不同，这条路径模拟米家 App 的"手机蓝牙直连"：
// 本机作为 GATT 客户端连接插座，在 0xFE95 服务上完成安全芯片登录，然后用
// MIoT spec v2 帧直接读写 siid/piid。它不依赖 NetKey/AppKey，也不需要网关，
// 因此可用于"已入网但网关控制无响应"的插座。
//
// 传输层完全建立在 tinygo.org/x/bluetooth（BlueZ D-Bus 后端）之上，不直接
// 触碰 HCI，普通用户权限即可运行。
//
// 关键时序（缺一不可，均已由同型号实测与米家 App 逆向确认）：
//   - A4 之后必须等设备完成 MNG 协商（dmtu 可能从 242 降到 18）；
//   - ECDH 公钥与登录证明都必须走 CTR 分包：先发 00 00 00 <pkg> 01 00，
//     等设备回 00 00 01 01（RCV_RDY）后立刻发 01 00 || payload；
//   - 收到 0x51 之后必须在约 50ms 内发一次 F0 版本交换，否则设备只回通道层
//     ACK，不再响应任何 spec 请求；
//   - 每收到一个 0x001B 数据帧都必须回 00 00 03 00，否则设备停止下发。

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
	ble "tinygo.org/x/bluetooth"
)

const (
	// gattDefaultTimeout 是一次完整"连接→登录→读写→断开"的时间上限。
	gattDefaultTimeout = 45 * time.Second
	// gattExchangeTimeout 是单个 spec 请求等待应答的时间。
	gattExchangeTimeout = 3 * time.Second
	// gattHandshakeTimeout 是认证阶段等待设备响应的时间。
	gattHandshakeTimeout = 5 * time.Second
	// gattMTUMinimum 是发送 66 字节公钥帧所需的最小 ATT MTU。
	gattMTUMinimum = 69
)

// GATTClient 复用同一个蓝牙适配器执行直连控制，本身不持有连接。
type GATTClient struct {
	adapter   *ble.Adapter
	adapterID string // nil 适配器时自己创建，用于定位 BlueZ 对象路径
}

// gattSessions 串行化同一进程内的直连会话：一个适配器同时只服务一台插座。
var gattSessions sync.Mutex

// OpenGATTMesh 返回一个使用给定适配器的 GATT 直连客户端。
// 传 nil 时新建一个独立适配器（默认 hci0，可用 PI_PANEL_GATT_ADAPTER 覆盖），
// 避免与 internal/bluetooth 共用 DefaultAdapter 的可变状态。
func OpenGATTMesh(adapter *ble.Adapter) (*GATTClient, error) {
	client := &GATTClient{adapter: adapter}
	if adapter == nil {
		client.adapterID = gattAdapterID()
		client.adapter = ble.NewAdapter(client.adapterID)
	}
	if client.adapter == nil {
		return nil, fmt.Errorf("%w: 没有可用的蓝牙适配器", ErrGATTUnsupported)
	}
	return client, nil
}

// SetPower 通过 GATT 直连把 siid/piid 对应的布尔属性设置为 on。
//
// 流程与米家 App 一致：读取初值 → 需要时写入一次 → 再读取回验 → 断开。
// 已是目标状态时不会重复写继电器。mac 为 12 位十六进制（可带冒号分隔），
// ltmk 为云端下发的 32 字节 gatt_ltmk。
func (c *GATTClient) SetPower(ctx context.Context, mac string, ltmk []byte, siid, piid int, on bool) error {
	return c.setPower(ctx, mac, ltmk, siid, piid, on, false)
}

// setPower 是 SetPower 的内部实现。force=true 时即使当前状态已等于目标也会
// 写一次同样的值，用于集成测试验证 SET 路径而不改变继电器状态。
func (c *GATTClient) setPower(ctx context.Context, mac string, ltmk []byte, siid, piid int, on, force bool) error {
	if c == nil || c.adapter == nil {
		return fmt.Errorf("%w: GATT 客户端未初始化", ErrGATTUnsupported)
	}
	if len(ltmk) != miotLTMKLength {
		return fmt.Errorf("%w: gatt_ltmk 必须为 %d 字节", ErrGATTProtocol, miotLTMKLength)
	}
	if siid < 0 || siid > 0xff {
		return fmt.Errorf("%w: siid %d 超出范围", ErrGATTProtocol, siid)
	}
	if piid < 0 || piid > 0xffff {
		return fmt.Errorf("%w: piid %d 超出范围", ErrGATTProtocol, piid)
	}
	address, err := normalizeGATTMAC(mac)
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, gattDefaultTimeout)
		defer cancel()
	}

	done := make(chan error, 1)
	go func() {
		// 锁在 goroutine 内获取：即使调用方 ctx 取消，会话也会自然结束后
		// 才允许下一次连接，避免两条 GATT 会话抢占同一台设备。
		gattSessions.Lock()
		defer gattSessions.Unlock()
		done <- c.run(ctx, address, ltmk, byte(siid), uint16(piid), on, force)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return fmt.Errorf("%w: %v", ErrGATTTimeout, ctx.Err())
	}
}

// gattAdapterID 返回直连使用的 BlueZ 适配器 ID。
func gattAdapterID() string {
	if id := strings.TrimSpace(os.Getenv("PI_PANEL_GATT_ADAPTER")); id != "" {
		return id
	}
	return "hci0"
}

// normalizeGATTMAC 校验并规范化 MAC（接受 98:17:1A:5C:88:9E 或 12 位裸十六进制）。
func normalizeGATTMAC(mac string) (string, error) {
	cleaned := strings.ToUpper(strings.TrimSpace(mac))
	cleaned = strings.NewReplacer(":", "", "-", "", ".", "").Replace(cleaned)
	if len(cleaned) != 12 {
		return "", fmt.Errorf("%w: 蓝牙地址 %q 非法", ErrGATTProtocol, mac)
	}
	for _, r := range cleaned {
		if (r < '0' || r > '9') && (r < 'A' || r > 'F') {
			return "", fmt.Errorf("%w: 蓝牙地址 %q 非法", ErrGATTProtocol, mac)
		}
	}
	var out strings.Builder
	for i := 0; i < 12; i += 2 {
		if i > 0 {
			out.WriteByte(':')
		}
		out.WriteString(cleaned[i : i+2])
	}
	return out.String(), nil
}

type gattCharKind int

const (
	gattKindControl gattCharKind = iota
	gattKindAuth
	gattKindDataUp
	gattKindDataDown
	gattKindMCU
)

func (k gattCharKind) String() string {
	switch k {
	case gattKindControl:
		return "0x0010"
	case gattKindAuth:
		return "0x0016"
	case gattKindDataUp:
		return "0x001a"
	case gattKindDataDown:
		return "0x001b"
	case gattKindMCU:
		return "0x001c"
	default:
		return "?"
	}
}

type gattNotification struct {
	kind gattCharKind
	data []byte
}

type gattState struct {
	dmtu          int
	mngDone       bool
	authReady     bool
	authComplete  bool
	loginOK       bool
	loginRejected bool
	devicePub     []byte
	dataReady     bool
	responses     map[uint16][]byte
	protocolErr   error
}

type gattSession struct {
	ctrl ble.DeviceCharacteristic
	auth ble.DeviceCharacteristic
	up   ble.DeviceCharacteristic
	down ble.DeviceCharacteristic
	mcu  ble.DeviceCharacteristic

	notifs chan gattNotification
	stopCh chan struct{}
	stop   sync.Once

	writeMu sync.Mutex
	mu      sync.Mutex
	sig     chan struct{}
	state   gattState
	session *miotSession
}

func newGATTSession(ctrl, auth, up, down, mcu ble.DeviceCharacteristic, dmtu int) *gattSession {
	if dmtu <= 0 {
		dmtu = gattChannelMTU
	}
	return &gattSession{
		ctrl:   ctrl,
		auth:   auth,
		up:     up,
		down:   down,
		mcu:    mcu,
		notifs: make(chan gattNotification, 256),
		stopCh: make(chan struct{}),
		sig:    make(chan struct{}),
		state:  gattState{dmtu: dmtu, responses: map[uint16][]byte{}},
	}
}

func (s *gattSession) start() error {
	chars := []struct {
		kind gattCharKind
		char *ble.DeviceCharacteristic
	}{
		{gattKindControl, &s.ctrl},
		{gattKindAuth, &s.auth},
		{gattKindDataUp, &s.up},
		{gattKindDataDown, &s.down},
		{gattKindMCU, &s.mcu},
	}
	for _, entry := range chars {
		kind := entry.kind
		if err := entry.char.EnableNotifications(func(buf []byte) {
			data := append([]byte(nil), buf...)
			select {
			case s.notifs <- gattNotification{kind: kind, data: data}:
			case <-s.stopCh:
			}
		}); err != nil {
			return fmt.Errorf("%w: 订阅特征 %s 失败: %v", ErrGATTIO, kind, err)
		}
	}
	go s.loop()
	return nil
}

func (s *gattSession) close() {
	s.stop.Do(func() { close(s.stopCh) })
}

func (s *gattSession) loop() {
	for {
		select {
		case n := <-s.notifs:
			s.handleNotification(n)
		case <-s.stopCh:
			return
		}
	}
}

// signalLocked 用"关闭并替换 channel"的方式广播状态变化，支持带超时的等待。
func (s *gattSession) signalLocked() {
	close(s.sig)
	s.sig = make(chan struct{})
}

func (s *gattSession) update(fn func(*gattState)) {
	s.mu.Lock()
	fn(&s.state)
	s.signalLocked()
	s.mu.Unlock()
}

func (s *gattSession) fail(err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	if s.state.protocolErr == nil {
		s.state.protocolErr = err
	}
	s.signalLocked()
	s.mu.Unlock()
}

func (s *gattSession) wait(ctx context.Context, timeout time.Duration, check func(*gattState) (bool, error)) error {
	deadline := time.Now().Add(timeout)
	for {
		s.mu.Lock()
		ok, err := check(&s.state)
		sig := s.sig
		s.mu.Unlock()
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("%w: 等待设备响应超时（%s）", ErrGATTTimeout, timeout)
		}
		timer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("%w: %v", ErrGATTTimeout, ctx.Err())
		case <-sig:
			timer.Stop()
		case <-timer.C:
			return fmt.Errorf("%w: 等待设备响应超时（%s）", ErrGATTTimeout, timeout)
		}
	}
}

func (s *gattSession) write(char ble.DeviceCharacteristic, payload []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := char.WriteWithoutResponse(payload); err != nil {
		return fmt.Errorf("%w: 写入 GATT 特征失败: %v", ErrGATTIO, err)
	}
	return nil
}

func (s *gattSession) handleNotification(n gattNotification) {
	if len(n.data) == 0 {
		return
	}
	slog.Debug("[xiaomi][GATT] 通知", "char", n.kind, "hex", hex.EncodeToString(n.data))
	switch n.kind {
	case gattKindControl:
		s.handleControl(n.data)
	case gattKindAuth:
		s.handleAuth(n.data)
	case gattKindDataUp:
		s.handleDataUp(n.data)
	case gattKindDataDown:
		s.handleDataDown(n.data)
	}
}

// handleControl 处理 0x0010 上的登录结果；个别固件也会在这个特征上发通道层
// 帧（MNG/CTR），与 0x0016 一样交给统一处理。
func (s *gattSession) handleControl(data []byte) {
	if len(data) >= 4 && data[0] == 0 && data[1] == 0 {
		s.handleAuth(data)
		return
	}
	switch {
	case bytes.Equal(data, []byte{0x51, 0, 0, 0}):
		s.update(func(st *gattState) { st.loginOK = true })
	case data[0] == 0x52:
		s.update(func(st *gattState) { st.loginRejected = true })
	}
}

// handleAuth 处理 0x0016 上的 MNG / CTR / 单帧。
func (s *gattSession) handleAuth(data []byte) {
	if len(data) < 4 || data[0] != 0 || data[1] != 0 {
		return
	}
	switch data[2] {
	case 0: // CTR 包声明：00 00 00 <pkg> <frames LE16>
		// 设备主动分包时必须立刻回 RCV_RDY。
		_ = s.write(s.auth, []byte{0, 0, 1, data[3], 1, 1})
	case 1: // ACK：status=1 RCV_RDY，status=0 收齐
		switch data[3] {
		case 1:
			s.update(func(st *gattState) { st.authReady = true })
		case 0:
			s.update(func(st *gattState) { st.authComplete = true })
		case 5:
			// 设备要求重传缺失帧：当前实现每次只发一帧，直接判协议错误。
			s.fail(fmt.Errorf("%w: 设备要求重传认证帧", ErrGATTProtocol))
		}
	case 2: // 单帧：00 00 02 <pkg> <payload>
		if data[3] != 3 || len(data[4:]) != 64 {
			return
		}
		payload := append([]byte(nil), data[4:]...)
		s.update(func(st *gattState) { st.devicePub = payload })
	case 4: // MNG 协商：00 00 04 <id> <payload>
		s.handleMNG(data[3], data[4:])
	}
}

func (s *gattSession) handleMNG(id byte, payload []byte) {
	s.mu.Lock()
	dmtu := s.state.dmtu
	s.mu.Unlock()
	switch id {
	case 0:
		devDM := gattChannelMTU
		if len(payload) > 1 {
			devDM = int(payload[1])
		}
		if devDM > 0 && devDM < dmtu {
			dmtu = devDM
		}
		reply := []byte{0, 0, 5, 0, 6, byte(dmtu)}
		slog.Debug("[xiaomi][GATT] 回复 MNG0", "dmtu", dmtu)
		if err := s.write(s.auth, reply); err != nil {
			s.fail(err)
			return
		}
		s.update(func(st *gattState) { st.dmtu = dmtu })
	case 1:
		size := len(payload) + 2
		if size != dmtu {
			size = 18
		}
		reply := make([]byte, 4, size+2)
		reply[0], reply[1], reply[2], reply[3] = 0, 0, 5, 1
		for i := 0; i < size-2; i++ {
			reply = append(reply, byte(size))
		}
		slog.Debug("[xiaomi][GATT] 回复 MNG1", "size", size)
		if err := s.write(s.auth, reply); err != nil {
			s.fail(err)
			return
		}
		s.update(func(st *gattState) {
			st.dmtu = size
			st.mngDone = true
		})
	}
}

// handleDataUp 处理 0x001A 上的通道层 ACK。
func (s *gattSession) handleDataUp(data []byte) {
	if len(data) < 4 {
		return
	}
	if data[0] == 0 && data[1] == 0 && data[2] == 1 {
		switch data[3] {
		case 1: // RCV_RDY
			s.update(func(st *gattState) { st.dataReady = true })
		case 5:
			s.fail(fmt.Errorf("%w: 设备要求重传数据帧", ErrGATTProtocol))
		}
	}
}

// handleDataDown 处理 0x001B 上的加密 spec 帧。
func (s *gattSession) handleDataDown(data []byte) {
	if len(data) < 4 || data[0] != 0 || data[1] != 0 || data[2] != 2 || data[3] != 0 {
		return
	}
	// 每个下行帧都必须 ACK，否则设备不再推送。
	_ = s.write(s.down, []byte{0, 0, 3, 0})
	if len(data) < 4+2+miotCCMTagSize {
		return
	}
	s.mu.Lock()
	sess := s.session
	s.mu.Unlock()
	if sess == nil {
		return
	}
	_, plain, err := sess.decryptData(data[4:])
	if err != nil {
		s.fail(fmt.Errorf("%w: 数据帧解密失败", ErrGATTProtocol))
		return
	}
	frame, err := parseMIOTPacket(plain)
	if err != nil {
		s.fail(err)
		return
	}
	switch frame.Opcode {
	case miotOpPropertyChanged, miotOpEvent:
		// 设备主动上报与当前请求无关，直接忽略（已 ACK）。
		return
	}
	s.update(func(st *gattState) { st.responses[frame.TID] = plain })
}

// sendAuthFrame 通过 CTR 分包向 0x0016 发送一帧认证数据。
func (s *gattSession) sendAuthFrame(ctx context.Context, pkg byte, payload []byte) error {
	s.update(func(st *gattState) {
		st.authReady = false
		st.authComplete = false
		if pkg == 3 {
			st.devicePub = nil
		}
	})
	if err := s.write(s.auth, []byte{0, 0, 0, pkg, 1, 0}); err != nil {
		return err
	}
	if err := s.wait(ctx, gattHandshakeTimeout, func(st *gattState) (bool, error) {
		if st.protocolErr != nil {
			return false, st.protocolErr
		}
		return st.authReady, nil
	}); err != nil {
		return err
	}
	frame := make([]byte, 2+len(payload))
	frame[0], frame[1] = 1, 0
	copy(frame[2:], payload)
	return s.write(s.auth, frame)
}

// exchange 发送一个 spec 请求并等待同 tid 的应答明文。
func (s *gattSession) exchange(ctx context.Context, packet []byte, tid, counter uint16) ([]byte, error) {
	s.mu.Lock()
	sess := s.session
	s.mu.Unlock()
	if sess == nil {
		return nil, fmt.Errorf("%w: 尚未完成登录", ErrGATTProtocol)
	}
	encrypted, err := sess.encryptData(counter, 0, packet)
	if err != nil {
		return nil, err
	}
	s.update(func(st *gattState) {
		st.dataReady = false
		delete(st.responses, tid)
	})
	if err := s.write(s.up, []byte{0, 0, 0, 0, 1, 0}); err != nil {
		return nil, err
	}
	if err := s.wait(ctx, gattExchangeTimeout, func(st *gattState) (bool, error) {
		if st.protocolErr != nil {
			return false, st.protocolErr
		}
		return st.dataReady, nil
	}); err != nil {
		return nil, err
	}
	frame := make([]byte, 2+len(encrypted))
	frame[0], frame[1] = 1, 0
	copy(frame[2:], encrypted)
	if err := s.write(s.up, frame); err != nil {
		return nil, err
	}
	var response []byte
	if err := s.wait(ctx, gattExchangeTimeout, func(st *gattState) (bool, error) {
		if st.protocolErr != nil {
			return false, st.protocolErr
		}
		if plain, ok := st.responses[tid]; ok {
			response = plain
			return true, nil
		}
		return false, nil
	}); err != nil {
		return nil, err
	}
	return response, nil
}

// login 完成 MCU 信息交换、MNG 协商与安全芯片登录，返回后会话密钥已就绪。
func (s *gattSession) login(ctx context.Context, ltmk []byte) error {
	// 1. MCU 信息交换。失败不影响主流程（部分固件不实现该特征的内容）。
	for _, packet := range [][]byte{{0x00}, {0x08, 0x01, 0x00}, {0x03}} {
		if err := s.write(s.mcu, packet); err != nil {
			slog.Debug("[xiaomi][GATT] MCU 信息交换写入失败", "error", err)
		}
		if err := sleepCtx(ctx, 250*time.Millisecond); err != nil {
			return err
		}
	}

	// 2. A4 触发 MNG 协商（设备会先用 0x0010 再走 0x0016）。
	if err := s.write(s.ctrl, []byte{0xa4}); err != nil {
		return err
	}
	if err := s.wait(ctx, gattHandshakeTimeout, func(st *gattState) (bool, error) {
		if st.protocolErr != nil {
			return false, st.protocolErr
		}
		return st.mngDone, nil
	}); err != nil {
		return fmt.Errorf("%w: MNG 协商未完成", ErrGATTTimeout)
	}
	if err := sleepCtx(ctx, 100*time.Millisecond); err != nil {
		return err
	}

	// 3. 登录请求 + ECDH 公钥。
	if err := s.write(s.ctrl, []byte{0x50, 0, 0, 0}); err != nil {
		return err
	}
	if err := sleepCtx(ctx, 200*time.Millisecond); err != nil {
		return err
	}
	privateKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("%w: 生成 ECDH 密钥失败", ErrGATTProtocol)
	}
	publicKey := privateKey.PublicKey().Bytes()
	if err := s.sendAuthFrame(ctx, 3, publicKey[1:]); err != nil {
		return err
	}
	if err := s.wait(ctx, gattHandshakeTimeout, func(st *gattState) (bool, error) {
		if st.protocolErr != nil {
			return false, st.protocolErr
		}
		return st.devicePub != nil && st.authComplete, nil
	}); err != nil {
		return fmt.Errorf("%w: 未收到设备公钥或收齐确认", ErrGATTTimeout)
	}
	if err := s.write(s.auth, []byte{0, 0, 3, 0}); err != nil {
		return err
	}
	if err := sleepCtx(ctx, 250*time.Millisecond); err != nil {
		return err
	}

	// 4. ECDH + HKDF(gatt_ltmk) 派生会话密钥，并发送登录证明。
	s.mu.Lock()
	devicePublic := append([]byte(nil), s.state.devicePub...)
	s.mu.Unlock()
	deviceKey, err := ecdh.P256().NewPublicKey(append([]byte{0x04}, devicePublic...))
	if err != nil {
		return fmt.Errorf("%w: 设备公钥格式非法", ErrGATTProtocol)
	}
	shared, err := privateKey.ECDH(deviceKey)
	if err != nil {
		return fmt.Errorf("%w: ECDH 协商失败", ErrGATTProtocol)
	}
	session, err := deriveMIOTSession(shared, ltmk)
	if err != nil {
		return err
	}
	proof, err := session.loginProof(devicePublic)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.session = session
	s.mu.Unlock()
	if err := s.sendAuthFrame(ctx, 5, proof); err != nil {
		return err
	}
	return s.wait(ctx, gattHandshakeTimeout, func(st *gattState) (bool, error) {
		if st.protocolErr != nil {
			return false, st.protocolErr
		}
		if st.loginRejected {
			return false, fmt.Errorf("%w: 登录失败（0x52），gatt_ltmk 可能不正确", ErrGATTRejected)
		}
		return st.loginOK, nil
	})
}

// setBoolProperty 读取→按需写入→回读，完成一次绝对开关控制。
func (s *gattSession) setBoolProperty(ctx context.Context, siid byte, piid uint16, on, force bool) error {
	// F0 版本交换：必须在登录后立刻执行，否则后续 spec 请求全部无响应。
	f0, err := encodeMIOTPacket(1, miotOpProtocolVerify, nil)
	if err != nil {
		return err
	}
	response, err := s.exchange(ctx, f0, 1, 0)
	if err != nil {
		return fmt.Errorf("%w: F0 版本交换失败", ErrGATTTimeout)
	}
	if frame, err := parseMIOTPacket(response); err != nil || frame.Opcode != miotOpProtocolVerify {
		return fmt.Errorf("%w: F0 应答非法", ErrGATTProtocol)
	}

	const (
		tidInitial = uint16(0x7201)
		tidSet     = uint16(0x7202)
		tidVerify  = uint16(0x7203)
	)
	initial, err := s.readBoolProperty(ctx, tidInitial, siid, piid, 1)
	if err != nil {
		return err
	}

	counter := uint16(2)
	if initial != on || force {
		packet, err := encodeMIOTSetBool(tidSet, siid, piid, on)
		if err != nil {
			return err
		}
		response, err = s.exchange(ctx, packet, tidSet, counter)
		if err != nil {
			return err
		}
		frame, err := parseMIOTPacket(response)
		if err != nil {
			return err
		}
		props, err := parseSetPropertyResponse(frame)
		if err != nil {
			return err
		}
		if len(props) != 1 || props[0].SIID != siid || props[0].PIID != piid {
			return fmt.Errorf("%w: 写属性应答与请求不匹配", ErrGATTProtocol)
		}
		if props[0].Status != 0 {
			return fmt.Errorf("%w: 写属性返回状态码 %d", ErrGATTRejected, props[0].Status)
		}
		counter++
	}

	observed, err := s.readBoolProperty(ctx, tidVerify, siid, piid, counter)
	if err != nil {
		return err
	}
	if observed != on {
		return fmt.Errorf("%w: 设备回读状态为 %v，与目标 %v 不一致", ErrGATTRejected, observed, on)
	}
	return nil
}

func (s *gattSession) readBoolProperty(ctx context.Context, tid uint16, siid byte, piid uint16, counter uint16) (bool, error) {
	packet, err := encodeMIOTGet(tid, siid, piid)
	if err != nil {
		return false, err
	}
	response, err := s.exchange(ctx, packet, tid, counter)
	if err != nil {
		return false, err
	}
	frame, err := parseMIOTPacket(response)
	if err != nil {
		return false, err
	}
	if frame.TID != tid {
		return false, fmt.Errorf("%w: 属性应答 tid 不匹配", ErrGATTProtocol)
	}
	props, err := parseGetPropertyResponse(frame)
	if err != nil {
		return false, err
	}
	if len(props) != 1 || props[0].SIID != siid || props[0].PIID != piid {
		return false, fmt.Errorf("%w: 属性应答与请求不匹配", ErrGATTProtocol)
	}
	return props[0].boolValue()
}

// run 执行一次完整会话：连接、发现特征、登录、读写、断开。
func (c *GATTClient) run(ctx context.Context, address string, ltmk []byte, siid byte, piid uint16, on, force bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.adapter.Enable(); err != nil {
		return fmt.Errorf("%w: 启用蓝牙适配器失败: %v", ErrGATTUnsupported, err)
	}
	device, err := connectGATTDevice(c.adapter, address)
	if err != nil {
		return err
	}
	defer func() {
		if disconnectErr := device.Disconnect(); disconnectErr != nil {
			slog.Debug("[xiaomi][GATT] 断开连接失败", "error", disconnectErr)
			return
		}
		// 等链路真正断开再释放会话锁；否则紧接着的第二次控制可能被设备
		// 当成"已登录会话"而拒绝（实测 0x52）。
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if connected, err := device.Connected(); err == nil && !connected {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		slog.Debug("[xiaomi][GATT] 等待断开超时")
	}()

	chars, err := discoverGATTCharacteristics(device)
	if err != nil {
		return err
	}

	// BlueZ 默认不一定把 ATT MTU 协商到能装下 66 字节认证帧的大小。
	// AcquireNotify 带 mtu 选项可以强制协商并把结果带回来；失败时退回
	// BlueZ 的 MTU 属性。MNG 协商里声明的 dmtu 必须 <= MTU-3，否则设备的
	// MNG1 测试帧会超出单次通知上限（真机验证：声明 242 时设备不回 MNG1）。
	mtu := 0
	if c.adapterID != "" {
		if negotiated, err := bumpGATTMTU(c.adapterID, address, 247); err != nil {
			slog.Debug("[xiaomi][GATT] MTU 预协商失败", "error", err)
		} else {
			mtu = int(negotiated)
		}
	}
	if mtu == 0 {
		if value, err := chars[miotCharAuth].GetMTU(); err == nil {
			mtu = int(value)
		}
	}
	if mtu > 0 && mtu < gattMTUMinimum {
		return fmt.Errorf("%w: ATT MTU %d 小于 %d，无法发送认证帧", ErrGATTIO, mtu, gattMTUMinimum)
	}
	channelMTU := channelDMTU(mtu)
	slog.Debug("[xiaomi][GATT] MTU 协商结果", "att_mtu", mtu, "channel_dmtu", channelMTU)

	session := newGATTSession(chars[miotCharControl], chars[miotCharAuth],
		chars[miotCharDataUp], chars[miotCharDataDown], chars[miotCharMCU], channelMTU)
	if err := session.start(); err != nil {
		return err
	}
	defer session.close()

	if err := session.login(ctx, ltmk); err != nil {
		return err
	}
	if err := session.setBoolProperty(ctx, siid, piid, on, force); err != nil {
		return err
	}
	slog.Info("[xiaomi][GATT] 直连控制成功", "device", address, "siid", siid, "piid", piid, "on", on)
	return nil
}

// bumpGATTMTU 通过 BlueZ 的 AcquireNotify(mtu) 触发一次 ATT MTU 协商，
// 然后立刻关闭返回的管道。BlueZ 的 D-Bus 写接口本身不提供 MTU 参数，
// 不先协商的话 66 字节的公钥帧会被内核按 MTU-3 拒绝。
func bumpGATTMTU(adapterID, address string, mtu uint16) (uint16, error) {
	conn, err := dbus.SystemBus()
	if err != nil {
		return 0, err
	}
	devicePath := dbus.ObjectPath("/org/bluez/" + adapterID + "/dev_" + strings.ReplaceAll(address, ":", "_"))
	var objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := conn.Object("org.bluez", "/").
		Call("org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0).Store(&objects); err != nil {
		return 0, err
	}
	prefix := string(devicePath) + "/"
	var target dbus.ObjectPath
	for path, interfaces := range objects {
		if !strings.HasPrefix(string(path), prefix) {
			continue
		}
		props, ok := interfaces["org.bluez.GattCharacteristic1"]
		if !ok {
			continue
		}
		uuid, _ := props["UUID"].Value().(string)
		if strings.HasPrefix(strings.ToLower(uuid), "00000010-") {
			target = path
			break
		}
	}
	if target == "" {
		return 0, fmt.Errorf("未找到 0x0010 特征")
	}
	var fd dbus.UnixFD
	var negotiated uint16
	call := conn.Object("org.bluez", target).Call("org.bluez.GattCharacteristic1.AcquireNotify", 0,
		map[string]interface{}{"mtu": mtu})
	if call.Err != nil {
		return 0, call.Err
	}
	if err := call.Store(&fd, &negotiated); err != nil {
		return 0, err
	}
	_ = unix.Close(int(fd))
	return negotiated, nil
}

// connectGATTDevice 先直接连接；BlueZ 缓存里没有该设备时做一次短暂扫描
// 再重试。tinygo 不会扫描，只按地址拼接设备对象路径，未缓存的设备会直接报
// "Does Not Exist"。
func connectGATTDevice(adapter *ble.Adapter, address string) (ble.Device, error) {
	var addr ble.Address
	addr.Set(address)
	device, err := adapter.Connect(addr, ble.ConnectionParams{})
	if err == nil {
		return device, nil
	}
	firstErr := err
	if !scanForGATTDevice(adapter, address, 6*time.Second) {
		return ble.Device{}, fmt.Errorf("%w: 连接 %s 失败: %v", ErrGATTIO, address, firstErr)
	}
	device, retryErr := adapter.Connect(addr, ble.ConnectionParams{})
	if retryErr != nil {
		return ble.Device{}, fmt.Errorf("%w: 连接 %s 失败: %v", ErrGATTIO, address,
			errors.Join(firstErr, retryErr))
	}
	return device, nil
}

// scanForGATTDevice 在限定时间内扫描目标地址，把设备放进 BlueZ 缓存。
// Scan 是阻塞调用，这里放到独立 goroutine，超时后反复尝试 StopScan：
// 扫描可能还没真正开始，单次 StopScan 会得到 errNotScanning。
func scanForGATTDevice(adapter *ble.Adapter, address string, timeout time.Duration) bool {
	result := make(chan bool, 1)
	go func() {
		found := false
		scanErr := adapter.Scan(func(_ *ble.Adapter, scanResult ble.ScanResult) {
			if !found && strings.EqualFold(scanResult.Address.String(), address) {
				found = true
				_ = adapter.StopScan()
			}
		})
		if scanErr != nil {
			slog.Debug("[xiaomi][GATT] 扫描设备失败", "error", scanErr)
		}
		result <- found
	}()
	select {
	case found := <-result:
		return found
	case <-time.After(timeout):
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := adapter.StopScan(); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case found := <-result:
		return found
	case <-time.After(2 * time.Second):
		return false
	}
}

// discoverGATTCharacteristics 打开 0xFE95 服务并返回按短 UUID 索引的特征。
func discoverGATTCharacteristics(device ble.Device) (map[uint16]ble.DeviceCharacteristic, error) {
	services, err := device.DiscoverServices(nil)
	if err != nil {
		return nil, fmt.Errorf("%w: 发现 GATT 服务失败: %v", ErrGATTIO, err)
	}
	var target *ble.DeviceService
	for i := range services {
		if uuid, ok := shortUUID(services[i].UUID()); ok && uuid == miotServiceShortUUID {
			target = &services[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("%w: 未找到 0xFE95 服务", ErrGATTUnsupported)
	}
	listed, err := target.DiscoverCharacteristics(nil)
	if err != nil {
		return nil, fmt.Errorf("%w: 发现 0xFE95 特征失败: %v", ErrGATTIO, err)
	}
	chars := make(map[uint16]ble.DeviceCharacteristic, len(listed))
	names := make([]string, 0, len(listed))
	for _, char := range listed {
		uuid, ok := shortUUID(char.UUID())
		if !ok {
			continue
		}
		chars[uuid] = char
		names = append(names, fmt.Sprintf("0x%04X", uuid))
	}
	required := []uint16{miotCharControl, miotCharAuth, miotCharDataUp, miotCharDataDown, miotCharMCU}
	missing := make([]string, 0)
	for _, uuid := range required {
		if _, ok := chars[uuid]; !ok {
			missing = append(missing, fmt.Sprintf("0x%04X", uuid))
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: 0xFE95 缺少直连特征 %s（实际发现 %s）",
			ErrGATTUnsupported, strings.Join(missing, ","), strings.Join(names, ","))
	}

	// 版本特征是可选的，只用于日志。
	if version, ok := chars[miotCharVersion]; ok {
		buf := make([]byte, 16)
		if n, err := version.Read(buf); err == nil {
			slog.Debug("[xiaomi][GATT] 设备固件版本", "hex", strings.ToUpper(fmt.Sprintf("%X", buf[:n])))
		}
	}
	return chars, nil
}

// shortUUID 返回 16 位 UUID；128 位 UUID 只接受蓝牙基础 UUID 形式。
func shortUUID(uuid ble.UUID) (uint16, bool) {
	if !uuid.Is32Bit() {
		return 0, false
	}
	return uuid.Get16Bit(), true
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("%w: %v", ErrGATTTimeout, ctx.Err())
	case <-timer.C:
		return nil
	}
}
