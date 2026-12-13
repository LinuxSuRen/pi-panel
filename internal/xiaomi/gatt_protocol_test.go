package xiaomi

import (
	"bytes"
	"crypto/ecdh"
	"encoding/hex"
	"errors"
	"testing"
)

// 帧格式取自 jsdfhasuh/ha-yutai-ble 对 yutai.plug.fsov7m 的实测实现
// （bool_set_packet 与 read_probe.parse_frame），并与米家 App 抓包一致。
func TestMIOTSpecPacketEncoding(t *testing.T) {
	cases := []struct {
		name   string
		packet []byte
		err    error
		want   string
	}{
		{
			name: "F0 protocol exchange",
			packet: func() []byte {
				p, err := encodeMIOTPacket(1, miotOpProtocolVerify, nil)
				if err != nil {
					t.Fatalf("encode F0: %v", err)
				}
				return p
			}(),
			want: "05200100f0",
		},
		{
			name: "get switch",
			packet: func() []byte {
				p, err := encodeMIOTGet(0x7201, 2, 1)
				if err != nil {
					t.Fatalf("encode get: %v", err)
				}
				return p
			}(),
			want: "092001720201020100",
		},
		{
			name: "set switch on",
			packet: func() []byte {
				p, err := encodeMIOTSetBool(0x7202, 2, 1, true)
				if err != nil {
					t.Fatalf("encode set: %v", err)
				}
				return p
			}(),
			want: "0c2002720001020100010001",
		},
		{
			name: "set switch off",
			packet: func() []byte {
				p, err := encodeMIOTSetBool(0x7202, 2, 1, false)
				if err != nil {
					t.Fatalf("encode set: %v", err)
				}
				return p
			}(),
			want: "0c2002720001020100010000",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hex.EncodeToString(tc.packet); got != tc.want {
				t.Fatalf("packet = %s, want %s", got, tc.want)
			}
			frame, err := parseMIOTPacket(tc.packet)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if frame.Version != 2 || int(frame.Opcode) >= 0x100 {
				t.Fatalf("frame = %+v", frame)
			}
		})
	}
}

func TestMIOTPacketValidation(t *testing.T) {
	if _, err := encodeMIOTPacket(1, 0, make([]byte, 0x1000)); !errors.Is(err, ErrGATTProtocol) {
		t.Fatalf("oversize encode error = %v", err)
	}
	cases := [][]byte{
		{0x05, 0x20},                   // 过短
		{0x08, 0x20, 0x01, 0x00, 0xF0}, // 长度字段不匹配
		{0x05, 0x30, 0x01, 0x00, 0xF0}, // 版本不是 2
	}
	for _, packet := range cases {
		if _, err := parseMIOTPacket(packet); !errors.Is(err, ErrGATTProtocol) {
			t.Fatalf("parse %x error = %v, want ErrGATTProtocol", packet, err)
		}
	}
}

func TestMIOTResponseParsing(t *testing.T) {
	get := mustHex(t, "0e20017203010201000000010001")
	frame, err := parseMIOTPacket(get)
	if err != nil {
		t.Fatalf("parse get: %v", err)
	}
	if frame.TID != 0x7201 || frame.Opcode != miotOpGetPropertyResp {
		t.Fatalf("get frame = %+v", frame)
	}
	props, err := parseGetPropertyResponse(frame)
	if err != nil {
		t.Fatalf("parse get body: %v", err)
	}
	if len(props) != 1 || props[0].SIID != 2 || props[0].PIID != 1 || props[0].Status != 0 {
		t.Fatalf("props = %+v", props)
	}
	if props[0].TypeLen != 0x0001 {
		t.Fatalf("typelen = 0x%04X, want 0x0001", props[0].TypeLen)
	}
	if on, err := props[0].boolValue(); err != nil || !on {
		t.Fatalf("boolValue = %v, %v", on, err)
	}

	setResponse := mustHex(t, "0b20027201010201000000")
	frame, err = parseMIOTPacket(setResponse)
	if err != nil {
		t.Fatalf("parse set response: %v", err)
	}
	props, err = parseSetPropertyResponse(frame)
	if err != nil {
		t.Fatalf("parse set response body: %v", err)
	}
	if len(props) != 1 || props[0].Status != 0 || props[0].SIID != 2 || props[0].PIID != 1 {
		t.Fatalf("set props = %+v", props)
	}
}

func TestMIOTBoolValueRejectsWrongType(t *testing.T) {
	cases := []miotProperty{
		{Status: 1, TypeLen: 0x0001, Value: []byte{0}},
		{Status: 0, TypeLen: 0x1001, Value: []byte{1}}, // uint8，不是 bool
		{Status: 0, TypeLen: 0x0001, Value: []byte{2}},
		{Status: 0, TypeLen: 0x0001, Value: []byte{1, 0}},
	}
	for _, prop := range cases {
		if _, err := prop.boolValue(); err == nil {
			t.Fatalf("boolValue(%+v) accepted", prop)
		}
	}
}

// 12 字节 nonce 的 CCM 向量由 Python cryptography（OpenSSL）生成：
// AESCCM(key, tag_length=4).encrypt(nonce, plaintext, None)。
func TestCCMSealOpenTwelveByteNonce(t *testing.T) {
	key := mustHex(t, "000102030405060708090a0b0c0d0e0f")
	nonce := mustHex(t, "101112131415161718191a1b")
	plain := mustHex(t, "01020304")
	sealed, err := ccmSeal(key, nonce, plain, nil, 4)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if got := hex.EncodeToString(sealed); got != "22b7baa401ffe88d" {
		t.Fatalf("sealed = %s, want 22b7baa401ffe88d", got)
	}
	opened, err := ccmOpen(key, nonce, sealed, nil, 4)
	if err != nil || !bytes.Equal(opened, plain) {
		t.Fatalf("open = %x, %v", opened, err)
	}
	sealed[0] ^= 1
	if _, err := ccmOpen(key, nonce, sealed, nil, 4); !errors.Is(err, ErrGATTProtocol) {
		t.Fatalf("tampered open error = %v", err)
	}
}

// RFC 3610 Packet Vector #1：13 字节 nonce、8 字节 tag、带 AAD。
func TestCCMRFC3610Vector(t *testing.T) {
	key := mustHex(t, "c0c1c2c3c4c5c6c7c8c9cacbcccdcecf")
	nonce := mustHex(t, "00000003020100a0a1a2a3a4a5")
	aad := mustHex(t, "0001020304050607")
	plain := mustHex(t, "08090a0b0c0d0e0f101112131415161718191a1b1c1d1e")
	want := mustHex(t, "588c979a61c663d2f066d0c2c0f989806d5f6b61dac38417e8d12cfdf926e0")
	sealed, err := ccmSeal(key, nonce, plain, aad, 8)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if !bytes.Equal(sealed, want) {
		t.Fatalf("sealed = %x, want %x", sealed, want)
	}
	opened, err := ccmOpen(key, nonce, sealed, aad, 8)
	if err != nil || !bytes.Equal(opened, plain) {
		t.Fatalf("open = %x, %v", opened, err)
	}
}

// RFC 5869 Test Case 1。
func TestHKDFSHA256(t *testing.T) {
	okm := hkdfSHA256(
		mustHex(t, "0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b"),
		mustHex(t, "000102030405060708090a0b0c"),
		mustHex(t, "f0f1f2f3f4f5f6f7f8f9"),
		42,
	)
	want := "3cb25f25faacd57a90434f64d0362f2a2d2d0a90cf1a5a4c5db02d56ecc4c5bf34007208d5b887185865"
	if got := hex.EncodeToString(okm); got != want {
		t.Fatalf("okm = %s, want %s", got, want)
	}
}

// 会话派生与证明使用的固定向量同样由 Python cryptography 生成：
// shared = ECDH(app_priv=0x01..0x20, device_pub)，ltmk = 0xa0..0xbf。
func TestMIOTSessionVectors(t *testing.T) {
	shared := mustHex(t, "ec559d31e54c6c292383fef21cd1747c331ffc66548e52b56d3588d06c992682")
	ltmk := make([]byte, 32)
	for i := range ltmk {
		ltmk[i] = byte(0xa0 + i)
	}
	session, err := deriveMIOTSession(shared, ltmk)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	wantOKM := "732d4b86969b1c7315e60967317f2b13946f8f7dff1e4f23d0cef7ee22df936e" +
		"64607899f619ba0f"
	got := hex.EncodeToString(append(append(append(append([]byte{}, session.rxKey...),
		session.txKey...), session.rxIV...), session.txIV...))
	if got != wantOKM {
		t.Fatalf("okm = %s, want %s", got, wantOKM)
	}

	// Go 侧独立验证 ECDH：app 私钥 0x01..0x20 与 Python 生成的设备公钥。
	appKey, err := ecdh.P256().NewPrivateKey(func() []byte {
		key := make([]byte, 32)
		for i := range key {
			key[i] = byte(i + 1)
		}
		return key
	}())
	if err != nil {
		t.Fatalf("app key: %v", err)
	}
	devicePub := mustHex(t, "68ec7cf08cd4106e43b14de895426522bd0a45150c027e45c7953434d747e7ba"+
		"e3af39a88ebbee8679bb61e7845c3a89cb9b5a3237c3fdb0b0587dbaf415118d")
	deviceECDH, err := ecdh.P256().NewPublicKey(append([]byte{0x04}, devicePub...))
	if err != nil {
		t.Fatalf("device key: %v", err)
	}
	derived, err := appKey.ECDH(deviceECDH)
	if err != nil {
		t.Fatalf("ecdh: %v", err)
	}
	if !bytes.Equal(derived, shared) {
		t.Fatalf("ecdh shared = %x, want %x", derived, shared)
	}

	proof, err := session.loginProof(devicePub)
	if err != nil {
		t.Fatalf("proof: %v", err)
	}
	if got := hex.EncodeToString(proof); got != "6ba7e97f9b602971" {
		t.Fatalf("proof = %s, want 6ba7e97f9b602971", got)
	}
}

func TestMIOTSessionFrames(t *testing.T) {
	shared := mustHex(t, "ec559d31e54c6c292383fef21cd1747c331ffc66548e52b56d3588d06c992682")
	ltmk := make([]byte, 32)
	for i := range ltmk {
		ltmk[i] = byte(0xa0 + i)
	}
	session, err := deriveMIOTSession(shared, ltmk)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	type vector struct {
		name    string
		packet  []byte
		counter uint16
		want    string
	}
	f0, _ := encodeMIOTPacket(1, miotOpProtocolVerify, nil)
	setPacket, _ := encodeMIOTSetBool(0x7202, 2, 1, true)
	getPacket, _ := encodeMIOTGet(0x7201, 2, 1)
	for _, tc := range []vector{
		{"F0", f0, 0, "00009d7d0d0fa0289f76b2"},
		{"set", setPacket, 1, "01009a8902f041bc766e429459180a66bc83"},
		{"get", getPacket, 2, "0200a7c6782dacdc42311126eb95b2"},
	} {
		encrypted, err := session.encryptData(tc.counter, 0, tc.packet)
		if err != nil {
			t.Fatalf("%s encrypt: %v", tc.name, err)
		}
		if got := hex.EncodeToString(encrypted); got != tc.want {
			t.Fatalf("%s encrypted = %s, want %s", tc.name, got, tc.want)
		}
		if binaryCounter := int(encrypted[0]) | int(encrypted[1])<<8; binaryCounter != int(tc.counter) {
			t.Fatalf("%s counter field = %d", tc.name, binaryCounter)
		}
	}

	// 用设备方向的密钥解密 App 抓包得到的 F0 应答。
	rxSession := &miotSession{
		rxKey: append([]byte{}, session.rxKey...),
		rxIV:  append([]byte{}, session.rxIV...),
	}
	response := mustHex(t, "00005030a9cb8ff1819ea645273aecbe9cf5a90d")
	counter, plain, err := rxSession.decryptData(response)
	if err != nil {
		t.Fatalf("decrypt response: %v", err)
	}
	if counter != 0 {
		t.Fatalf("response counter = %d", counter)
	}
	if got := hex.EncodeToString(plain); got != "0e20017203010201000000010001" {
		t.Fatalf("response plaintext = %s", got)
	}

	// 篡改密文必须被 CCM 拒绝。
	tampered := append([]byte{}, response...)
	tampered[len(tampered)-1] ^= 0xff
	if _, _, err := rxSession.decryptData(tampered); err == nil {
		t.Fatal("tampered response accepted")
	}
}

func TestMIOTNonceLayout(t *testing.T) {
	nonce := miotNonce([]byte{0x11, 0x22, 0x33, 0x44}, 0x0102, 0x0000)
	want := mustHex(t, "112233440000000002010000")
	if !bytes.Equal(nonce, want) {
		t.Fatalf("nonce = %x, want %x", nonce, want)
	}
	nonce = miotNonce([]byte{0x11, 0x22, 0x33, 0x44}, 0x0102, 0x0003)
	want = mustHex(t, "112233440000000002010300")
	if !bytes.Equal(nonce, want) {
		t.Fatalf("nonce with roll = %x, want %x", nonce, want)
	}
}

func TestDeriveMIOTSessionValidation(t *testing.T) {
	if _, err := deriveMIOTSession(nil, make([]byte, 32)); !errors.Is(err, ErrGATTProtocol) {
		t.Fatalf("short shared error = %v", err)
	}
	if _, err := deriveMIOTSession(make([]byte, 32), make([]byte, 16)); !errors.Is(err, ErrGATTProtocol) {
		t.Fatalf("short ltmk error = %v", err)
	}
}

func TestChannelDMTU(t *testing.T) {
	cases := map[int]int{
		0:   242, // 未知 MTU 时按最大值
		23:  18,  // 默认 ATT MTU
		116: 111, // 实测设备要求 MTU-5
		247: 242, // 设备自己上报的 dmtu
		517: 242,
	}
	for mtu, want := range cases {
		if got := channelDMTU(mtu); got != want {
			t.Errorf("channelDMTU(%d) = %d, want %d", mtu, got, want)
		}
	}
}
