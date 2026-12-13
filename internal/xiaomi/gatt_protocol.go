package xiaomi

// MIoT BLE Spec-v2 直连协议（安全芯片登录 + 加密数据通道）。
//
// 这条通道与 BlueZ Mesh 完全无关：手机/本机通过 0xFE95 服务上的 GATT 特征直接
// 与插座建立会话来读写 MIoT 属性（siid/piid），因此不需要 Mesh NetKey/AppKey，
// 也不占用网关。协议细节来自对米家 App 11.7.707 的逆向，并在同型号
// yutai.plug.fsov7m / yutai.plug.fsov8m 上实测打通；公开实现见
// https://github.com/jsdfhasuh/ha-yutai-ble （custom_components/yutai_ble/protocol），
// 同一套安全芯片通道也由 xiaomi.diffuser.xw002 的公开逆向文档互证：
// https://github.com/clairefiorettiythzr6802-eng/xiaomi-diffuser-ble/blob/main/docs/protocol-xw002-zh.md
//
// 协议分层：
//
//	GATT 0xFE95
//	  0x0010  控制通道：A4 协商 / 50 登录请求 / 51 成功 / 52 失败
//	  0x0016  认证通道：MNG 协商、CTR 分包、ECDH 公钥、登录证明
//	  0x001A  数据通道上行：App → 设备（spec 帧）
//	  0x001B  数据通道下行：设备 → App（spec 帧）+ ACK
//	  0x001C  MCU 信息交换（只写 00 / 08 01 00 / 03）
//
// 登录：
//
//	ikm = ECDH_shared(32B) || gatt_ltmk(32B)
//	okm = HKDF-SHA256(ikm, salt="miot-mesh-login-salt", info="miot-mesh-login-info", 64)
//	rxKey=okm[0:16]  txKey=okm[16:32]  rxIV=okm[32:36]  txIV=okm[36:40]
//	proof = AES-CCM(txKey, nonce=0x10..0x1B, tag=4, plaintext=CRC32(devicePub) LE32)
//
// 数据帧：
//
//	nonce(12) = IV(4) || 00 00 00 00 || counter(2 LE) || roll(2 LE)
//	上行 = 01 00 || counter(2 LE) || AES-CCM(txKey, plaintext, tag=4)
//	下行 = 00 00 02 00 || counter(2 LE) || AES-CCM(rxKey, plaintext, tag=4)
//
// spec 帧：
//
//	[u16 (2<<12)|总长][u16 tid][u8 opcode][body]
//
// 该文件只放与平台无关的帧/密码学逻辑，便于在任意平台做单元测试；
// GATT 传输在 gatt_linux.go。

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
)

// FE95 服务与安全芯片通道使用的特征短 UUID。
const (
	miotServiceShortUUID = uint16(0xfe95)
	miotCharVersion      = uint16(0x0004) // read：固件版本（可选）
	miotCharControl      = uint16(0x0010) // write/notify：A4、登录请求、登录结果
	miotCharAuth         = uint16(0x0016) // write/notify：MNG、CTR、ECDH、证明
	miotCharDataUp       = uint16(0x001a) // write/notify：App → 设备数据
	miotCharDataDown     = uint16(0x001b) // write/notify：设备 → App 数据 + ACK
	miotCharMCU          = uint16(0x001c) // write/notify：MCU 信息交换
)

// MIoT spec 帧的 opcode。
const (
	miotOpSetProperty     byte = 0x00
	miotOpSetPropertyResp byte = 0x01
	miotOpGetProperty     byte = 0x02
	miotOpGetPropertyResp byte = 0x03
	miotOpPropertyChanged byte = 0x04
	miotOpDoAction        byte = 0x05
	miotOpDoActionResp    byte = 0x06
	miotOpEvent           byte = 0x07
	miotOpProtocolVerify  byte = 0xF0
)

// gattChannelMTU 是 MNG 协商的 dmtu 上限（与米家 App 一致）。
const gattChannelMTU = 242

// channelDMTU 返回 MNG 协商中声明的 dmtu。
//
// 推导：设备发 MNG1 的通知帧是 4 字节头 + (dmtu-2) 字节载荷，共 dmtu+2 字节，
// 必须不超过单次通知上限 MTU-3，所以 dmtu ≤ MTU-5。
//
// 实测（BlueZ 5.82 + yutai.plug.fsov7m，固件 2.1.2_0012）：设备自己在
// ATT MTU 247 时上报 242；MTU 116 时必须回 111，回 113（MTU-3）时设备
// 发的 MNG1 超出通知上限被丢弃，握手停在 MNG 阶段。
func channelDMTU(mtu int) int {
	if mtu > 5 && mtu-5 < gattChannelMTU {
		return mtu - 5
	}
	return gattChannelMTU
}

// 登录握手派生的会话参数长度（与 App 侧一致）。
const (
	miotLTMKLength     = 32
	miotSessionKeyLen  = 64
	miotLoginSalt      = "miot-mesh-login-salt"
	miotLoginInfo      = "miot-mesh-login-info"
	miotCCMTagSize     = 4
	miotNonceSize      = 12
	miotProofNonceBase = 0x10
)

// 协议错误分类。GATT 传输层用这些哨兵值判断"设备不支持/参数错误"，
// 以便服务端回退 BlueZ Mesh。
var (
	// ErrGATTUnsupported 表示当前平台或设备不具备 MIoT BLE 直连能力。
	ErrGATTUnsupported = errors.New("GATT 直连不可用")
	// ErrGATTProtocol 表示帧格式、长度或密钥参数非法。
	ErrGATTProtocol = errors.New("GATT 直连协议错误")
	// ErrGATTRejected 表示设备明确拒绝登录或拒绝了属性读写。
	ErrGATTRejected = errors.New("GATT 直连请求被设备拒绝")
	// ErrGATTTimeout 表示等待设备响应超时。
	ErrGATTTimeout = errors.New("GATT 直连等待超时")
	// ErrGATTIO 表示 GATT 读写或连接失败。
	ErrGATTIO = errors.New("GATT 直连通信失败")
)

// miotSession 是一次登录派生出的对称密钥与 IV。
type miotSession struct {
	rxKey []byte
	txKey []byte
	rxIV  []byte
	txIV  []byte
}

// miotFrame 是解密后的 spec v2 帧。
type miotFrame struct {
	Version uint16
	TID     uint16
	Opcode  byte
	Body    []byte
}

// miotProperty 是属性应答中的一项。
type miotProperty struct {
	SIID    byte
	PIID    uint16
	Status  uint16
	TypeLen uint16
	Value   []byte
}

// encodeMIOTPacket 构造 spec v2 帧。长度字段的高 4 位固定为协议版本 2。
func encodeMIOTPacket(tid uint16, opcode byte, body []byte) ([]byte, error) {
	total := 5 + len(body)
	if total > 0x0fff {
		return nil, fmt.Errorf("%w: spec 帧过长（%d 字节）", ErrGATTProtocol, total)
	}
	out := make([]byte, total)
	binary.LittleEndian.PutUint16(out[0:2], uint16(0x2000|total))
	binary.LittleEndian.PutUint16(out[2:4], tid)
	out[4] = opcode
	copy(out[5:], body)
	return out, nil
}

// encodeMIOTGet 构造 GetProperty 请求（一次读一个属性，与 App 的常见路径一致）。
func encodeMIOTGet(tid uint16, siid byte, piid uint16) ([]byte, error) {
	body := []byte{1, siid, byte(piid), byte(piid >> 8)}
	return encodeMIOTPacket(tid, miotOpGetProperty, body)
}

// encodeMIOTSetBool 构造 SetProperty 请求。布尔属性的 typelen 是 0x0001
// （类型 0 = bool，长度 1），value 为 0/1。
func encodeMIOTSetBool(tid uint16, siid byte, piid uint16, on bool) ([]byte, error) {
	value := byte(0)
	if on {
		value = 1
	}
	body := []byte{1, siid, byte(piid), byte(piid >> 8), 0x01, 0x00, value}
	return encodeMIOTPacket(tid, miotOpSetProperty, body)
}

// parseMIOTPacket 校验并解析 spec v2 帧。
func parseMIOTPacket(packet []byte) (miotFrame, error) {
	if len(packet) < 5 {
		return miotFrame{}, fmt.Errorf("%w: spec 帧过短（%d 字节）", ErrGATTProtocol, len(packet))
	}
	header := binary.LittleEndian.Uint16(packet[0:2])
	version := header >> 12
	length := int(header & 0x0fff)
	if version != 2 {
		return miotFrame{}, fmt.Errorf("%w: 不支持的 spec 版本 %d", ErrGATTProtocol, version)
	}
	if length != len(packet) {
		return miotFrame{}, fmt.Errorf("%w: spec 帧长度字段 %d 与实际 %d 不一致", ErrGATTProtocol, length, len(packet))
	}
	return miotFrame{
		Version: version,
		TID:     binary.LittleEndian.Uint16(packet[2:4]),
		Opcode:  packet[4],
		Body:    packet[5:],
	}, nil
}

// parseGetPropertyResponse 解析 GetPropertyResp，返回帧内所有属性项。
func parseGetPropertyResponse(frame miotFrame) ([]miotProperty, error) {
	if frame.Opcode != miotOpGetPropertyResp {
		return nil, fmt.Errorf("%w: 期望 GetPropertyResp，收到 opcode 0x%02X", ErrGATTProtocol, frame.Opcode)
	}
	body := frame.Body
	if len(body) < 1 {
		return nil, fmt.Errorf("%w: 属性应答为空", ErrGATTProtocol)
	}
	count := int(body[0])
	body = body[1:]
	props := make([]miotProperty, 0, count)
	for i := 0; i < count; i++ {
		if len(body) < 5 {
			return nil, fmt.Errorf("%w: 属性应答被截断", ErrGATTProtocol)
		}
		prop := miotProperty{
			SIID:   body[0],
			PIID:   binary.LittleEndian.Uint16(body[1:3]),
			Status: binary.LittleEndian.Uint16(body[3:5]),
		}
		body = body[5:]
		if prop.Status == 0 {
			if len(body) < 2 {
				return nil, fmt.Errorf("%w: 属性值缺失", ErrGATTProtocol)
			}
			prop.TypeLen = binary.LittleEndian.Uint16(body[0:2])
			body = body[2:]
			valueLen := int(prop.TypeLen & 0x0fff)
			if len(body) < valueLen {
				return nil, fmt.Errorf("%w: 属性值长度越界", ErrGATTProtocol)
			}
			prop.Value = append([]byte(nil), body[:valueLen]...)
			body = body[valueLen:]
		}
		props = append(props, prop)
	}
	return props, nil
}

// parseSetPropertyResponse 解析 SetPropertyResp。
func parseSetPropertyResponse(frame miotFrame) ([]miotProperty, error) {
	if frame.Opcode != miotOpSetPropertyResp {
		return nil, fmt.Errorf("%w: 期望 SetPropertyResp，收到 opcode 0x%02X", ErrGATTProtocol, frame.Opcode)
	}
	body := frame.Body
	if len(body) < 1 {
		return nil, fmt.Errorf("%w: 写属性应答为空", ErrGATTProtocol)
	}
	count := int(body[0])
	body = body[1:]
	if len(body) < count*5 {
		return nil, fmt.Errorf("%w: 写属性应答被截断", ErrGATTProtocol)
	}
	props := make([]miotProperty, 0, count)
	for i := 0; i < count; i++ {
		props = append(props, miotProperty{
			SIID:   body[i*5],
			PIID:   binary.LittleEndian.Uint16(body[i*5+1 : i*5+3]),
			Status: binary.LittleEndian.Uint16(body[i*5+3 : i*5+5]),
		})
	}
	return props, nil
}

// boolValue 按 typelen 解释布尔属性值。严格要求 (type=0, len=1)，
// 避免把 uint8 的 2 之类误判成 true。
func (p miotProperty) boolValue() (bool, error) {
	if p.Status != 0 {
		return false, fmt.Errorf("%w: 属性状态码 %d", ErrGATTRejected, p.Status)
	}
	if p.TypeLen>>12 != 0 || int(p.TypeLen&0x0fff) != 1 || len(p.Value) != 1 {
		return false, fmt.Errorf("%w: 属性类型不是 bool（typelen=0x%04X）", ErrGATTProtocol, p.TypeLen)
	}
	switch p.Value[0] {
	case 0:
		return false, nil
	case 1:
		return true, nil
	default:
		return false, fmt.Errorf("%w: 布尔值 %d 非法", ErrGATTProtocol, p.Value[0])
	}
}

// deriveMIOTSession 用 ECDH 共享密钥与 gatt_ltmk 派生会话参数。
// ikm 顺序必须是 shared || ltmk（App 侧实测顺序，不能调换）。
func deriveMIOTSession(shared, ltmk []byte) (*miotSession, error) {
	if len(shared) != 32 {
		return nil, fmt.Errorf("%w: ECDH 共享密钥必须为 32 字节", ErrGATTProtocol)
	}
	if len(ltmk) != miotLTMKLength {
		return nil, fmt.Errorf("%w: gatt_ltmk 必须为 %d 字节", ErrGATTProtocol, miotLTMKLength)
	}
	ikm := make([]byte, 0, len(shared)+len(ltmk))
	ikm = append(ikm, shared...)
	ikm = append(ikm, ltmk...)
	okm := hkdfSHA256(ikm, []byte(miotLoginSalt), []byte(miotLoginInfo), miotSessionKeyLen)
	return &miotSession{
		rxKey: okm[0:16],
		txKey: okm[16:32],
		rxIV:  okm[32:36],
		txIV:  okm[36:40],
	}, nil
}

// loginProof 生成登录证明：AES-CCM(txKey, 0x10..0x1B, CRC32(devicePub) LE32)。
func (s *miotSession) loginProof(devicePublic []byte) ([]byte, error) {
	if len(devicePublic) != 64 {
		return nil, fmt.Errorf("%w: 设备公钥必须为 64 字节", ErrGATTProtocol)
	}
	sum := crc32.ChecksumIEEE(devicePublic)
	plain := []byte{byte(sum), byte(sum >> 8), byte(sum >> 16), byte(sum >> 24)}
	nonce := make([]byte, miotNonceSize)
	for i := range nonce {
		nonce[i] = byte(miotProofNonceBase + i)
	}
	return ccmSeal(s.txKey, nonce, plain, nil, miotCCMTagSize)
}

// miotNonce 构造 12 字节 AES-CCM nonce。
// roll 在 counter 符号位翻转时递增；单次短会话固定为 0。
func miotNonce(iv []byte, counter, roll uint16) []byte {
	nonce := make([]byte, miotNonceSize)
	copy(nonce[0:4], iv)
	binary.LittleEndian.PutUint16(nonce[8:10], counter)
	binary.LittleEndian.PutUint16(nonce[10:12], roll)
	return nonce
}

// encryptData 加密一个上行数据帧载荷，返回 counter(2 LE) || 密文。
func (s *miotSession) encryptData(counter, roll uint16, plain []byte) ([]byte, error) {
	sealed, err := ccmSeal(s.txKey, miotNonce(s.txIV, counter, roll), plain, nil, miotCCMTagSize)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 2+len(sealed))
	binary.LittleEndian.PutUint16(out[0:2], counter)
	copy(out[2:], sealed)
	return out, nil
}

// decryptData 解密一个下行数据帧载荷（counter(2 LE) || 密文）。
func (s *miotSession) decryptData(payload []byte) (uint16, []byte, error) {
	if len(payload) < 2+miotCCMTagSize {
		return 0, nil, fmt.Errorf("%w: 加密数据帧过短", ErrGATTProtocol)
	}
	counter := binary.LittleEndian.Uint16(payload[0:2])
	plain, err := ccmOpen(s.rxKey, miotNonce(s.rxIV, counter, 0), payload[2:], nil, miotCCMTagSize)
	if err != nil {
		return 0, nil, err
	}
	return counter, plain, nil
}

// hkdfSHA256 实现 RFC 5869 的 HKDF-SHA256（extract + expand）。
func hkdfSHA256(ikm, salt, info []byte, length int) []byte {
	if len(salt) == 0 {
		salt = make([]byte, sha256.Size)
	}
	extract := hmac.New(sha256.New, salt)
	extract.Write(ikm)
	prk := extract.Sum(nil)

	out := make([]byte, 0, length)
	var block []byte
	for counter := byte(1); len(out) < length; counter++ {
		expand := hmac.New(sha256.New, prk)
		expand.Write(block)
		expand.Write(info)
		expand.Write([]byte{counter})
		block = expand.Sum(nil)
		out = append(out, block...)
		if counter == 0xff && len(out) < length {
			// 255 个块仍不足时只能截断；对 64 字节的会话密钥不会发生。
			break
		}
	}
	return out[:length]
}

// ccmSeal 实现 RFC 3610 的 CCM AEAD。nonce 长度决定 L = 15 - len(nonce)，
// 这里同时覆盖 MIoT 的 12 字节 nonce（L=3）与 Mesh 侧的 13 字节 nonce（L=2）。
func ccmSeal(key, nonce, plain, aad []byte, tagSize int) ([]byte, error) {
	block, L, err := ccmParams(key, nonce, tagSize)
	if err != nil {
		return nil, err
	}
	if L < 8 && len(plain) >= 1<<(8*uint(L)) {
		return nil, fmt.Errorf("%w: CCM 明文超过长度域", ErrGATTProtocol)
	}

	// B0 = flags || nonce || l(m)
	var b0 [16]byte
	b0[0] = byte((tagSize-2)/2) << 3
	if len(aad) > 0 {
		b0[0] |= 0x40
	}
	b0[0] |= byte(L - 1)
	copy(b0[1:1+len(nonce)], nonce)
	ccmPutLength(b0[16-L:], len(plain))

	var mac [16]byte
	block.Encrypt(mac[:], b0[:])

	if len(aad) > 0 {
		// 编码后的 AAD 长度与 AAD 数据一起补零到 16 字节块。
		var hdr [2]byte
		binary.BigEndian.PutUint16(hdr[:], uint16(len(aad)))
		mac = ccmMACBlocks(block, mac, append(hdr[:], aad...))
	}
	mac = ccmMACBlocks(block, mac, plain)

	// S0 用于加密 tag。
	var ctr [16]byte
	ctr[0] = byte(L - 1)
	copy(ctr[1:1+len(nonce)], nonce)
	var s0 [16]byte
	block.Encrypt(s0[:], ctr[:])

	tag := make([]byte, tagSize)
	for i := 0; i < tagSize; i++ {
		tag[i] = mac[i] ^ s0[i]
	}

	out := make([]byte, len(plain)+tagSize)
	stream := make([]byte, len(plain))
	var ks [16]byte
	for off, i := 0, 1; off < len(plain); off, i = off+16, i+1 {
		ccmPutLength(ctr[16-L:], i)
		block.Encrypt(ks[:], ctr[:])
		n := len(plain) - off
		if n > 16 {
			n = 16
		}
		copy(stream[off:off+n], ks[:n])
	}
	subtle.XORBytes(out[:len(plain)], plain, stream)
	copy(out[len(plain):], tag)
	return out, nil
}

// ccmOpen 校验并解密 CCM 密文（密文尾部带 tag）。
func ccmOpen(key, nonce, sealed, aad []byte, tagSize int) ([]byte, error) {
	block, L, err := ccmParams(key, nonce, tagSize)
	if err != nil {
		return nil, err
	}
	if len(sealed) < tagSize {
		return nil, fmt.Errorf("%w: CCM 密文过短", ErrGATTProtocol)
	}
	body := sealed[:len(sealed)-tagSize]
	tag := sealed[len(sealed)-tagSize:]
	plain := make([]byte, len(body))

	var ctr [16]byte
	ctr[0] = byte(L - 1)
	copy(ctr[1:1+len(nonce)], nonce)
	var ks [16]byte
	for off, i := 0, 1; off < len(body); off, i = off+16, i+1 {
		ccmPutLength(ctr[16-L:], i)
		block.Encrypt(ks[:], ctr[:])
		n := len(body) - off
		if n > 16 {
			n = 16
		}
		subtle.XORBytes(plain[off:off+n], body[off:off+n], ks[:n])
	}

	expected, err := ccmSeal(key, nonce, plain, aad, tagSize)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(expected[len(expected)-tagSize:], tag) != 1 {
		return nil, fmt.Errorf("%w: CCM 校验失败", ErrGATTProtocol)
	}
	return plain, nil
}

func ccmParams(key, nonce []byte, tagSize int) (cipher.Block, int, error) {
	if len(key) != 16 {
		return nil, 0, fmt.Errorf("%w: AES-128 密钥必须为 16 字节", ErrGATTProtocol)
	}
	if len(nonce) < 7 || len(nonce) > 13 {
		return nil, 0, fmt.Errorf("%w: CCM nonce 长度 %d 非法", ErrGATTProtocol, len(nonce))
	}
	if tagSize < 4 || tagSize > 16 || tagSize%2 != 0 {
		return nil, 0, fmt.Errorf("%w: CCM tag 长度 %d 非法", ErrGATTProtocol, tagSize)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, 0, err
	}
	return block, 15 - len(nonce), nil
}

func ccmPutLength(dst []byte, value int) {
	for i := 0; i < len(dst); i++ {
		dst[i] = 0
	}
	v := uint64(value)
	for i := len(dst) - 1; i >= 0; i-- {
		dst[i] = byte(v)
		v >>= 8
	}
}

func ccmMACBlocks(block cipher.Block, mac [16]byte, data []byte) [16]byte {
	for len(data) > 0 {
		var blk [16]byte
		n := copy(blk[:], data)
		data = data[n:]
		for i := 0; i < 16; i++ {
			blk[i] ^= mac[i]
		}
		block.Encrypt(mac[:], blk[:])
	}
	return mac
}
