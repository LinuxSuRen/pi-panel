package xiaomi

import (
	"crypto/aes"
	"crypto/subtle"
	"encoding/binary"
	"errors"
)

// ---------------------------------------------------------------------------
// Bluetooth Mesh security functions (Mesh Profile 1.0.1, section 3.9.2).
// Implemented from the specification formulas and validated against the
// sample data published in the spec (see mesh_test.go).
// ---------------------------------------------------------------------------

// aesCMAC computes AES-128-CMAC (RFC 4493).
func aesCMAC(key, msg []byte) []byte {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err) // key length is validated by callers
	}
	// Subkeys.
	var l [16]byte
	block.Encrypt(l[:], l[:])
	k1, k2 := subkey(l[:])
	// Pad message to a multiple of 16, adding a 0x80 terminator when needed.
	n := (len(msg) + 15) / 16
	if n == 0 {
		n = 1
	}
	padded := make([]byte, n*16)
	complete := len(msg) > 0 && len(msg)%16 == 0
	copy(padded, msg)
	if !complete {
		padded[len(msg)] = 0x80
	}
	// Last block gets k1 (complete) or k2 (padded).
	sub := k1
	if !complete {
		sub = k2
	}
	for i := 0; i < 16; i++ {
		padded[len(padded)-16+i] ^= sub[i]
	}
	var x [16]byte
	var y [16]byte
	for i := 0; i < n; i++ {
		for j := 0; j < 16; j++ {
			y[j] = x[j] ^ padded[i*16+j]
		}
		block.Encrypt(x[:], y[:])
	}
	return x[:]
}

func subkey(l []byte) (k1, k2 []byte) {
	const rb = 0x87
	shift := func(in []byte) []byte {
		out := make([]byte, 16)
		carry := byte(0)
		for i := 15; i >= 0; i-- {
			out[i] = in[i]<<1 | carry
			carry = in[i] >> 7
		}
		if carry != 0 {
			out[15] ^= rb
		}
		return out
	}
	k1 = shift(l)
	k2 = shift(k1)
	return
}

// s1 SALT generation: s1(msg) = CMAC(0^128, msg).
func meshS1(msg []byte) []byte { return aesCMAC(make([]byte, 16), msg) }

// k1: T = CMAC(SALT, N); k1 = CMAC(T, P).
func meshK1(n, salt, p []byte) []byte {
	t := aesCMAC(salt, n)
	return aesCMAC(t, p)
}

type networkKeys struct {
	NID        byte
	Encryption []byte
	Privacy    []byte
}

// k2 derives NID, EncryptionKey and PrivacyKey from a NetKey.
func meshK2(netKey, p []byte) networkKeys {
	salt := meshS1([]byte("smk2"))
	t := aesCMAC(salt, netKey)
	// T1 = CMAC(T, T0 || P || 0x01), T2 = CMAC(T, T1 || P || 0x02), ...
	t1 := aesCMAC(t, append(append([]byte{}, p...), 0x01))
	t2 := aesCMAC(t, append(append(append([]byte{}, t1...), p...), 0x02))
	t3 := aesCMAC(t, append(append(append([]byte{}, t2...), p...), 0x03))
	return networkKeys{NID: t1[15] & 0x7f, Encryption: t2, Privacy: t3}
}

// k3 derives the 64-bit Network ID from a NetKey.
func meshK3(netKey []byte) []byte {
	t := aesCMAC(meshS1([]byte("smk3")), netKey)
	id := aesCMAC(t, []byte("id64\x01"))
	return id[8:]
}

// k4 derives the 7-bit AID from an AppKey.
func meshK4(appKey []byte) byte {
	t := aesCMAC(meshS1([]byte("smk4")), appKey)
	aid := aesCMAC(t, []byte("id6\x01"))
	return aid[15] & 0x3f
}

// ---------------------------------------------------------------------------
// Network PDUs
// ---------------------------------------------------------------------------

// NetworkPDUOptions parameterises network PDU encryption.
type NetworkPDUOptions struct {
	NetKey    []byte
	IVIndex   uint32
	CTL       bool
	TTL       byte
	Sequence  uint32
	Source    uint16
	Dest      uint16
	Transport []byte
}

// EncodeNetworkPDU builds the on-air Network PDU (NID|IVI, obfuscated header,
// encrypted DST||TransportPDU, NetMIC).
func EncodeNetworkPDU(o NetworkPDUOptions) ([]byte, error) {
	if len(o.NetKey) != 16 {
		return nil, errors.New("NetKey 必须为 16 字节")
	}
	keys := meshK2(o.NetKey, []byte{0x00})
	ctl := byte(0)
	if o.CTL {
		ctl = 1
	}
	// Network nonce: type, CTL/TTL, SEQ, SRC, pad, IV Index.
	nonce := make([]byte, 13)
	nonce[0] = 0x00
	nonce[1] = ctl<<7 | (o.TTL & 0x7f)
	putUint24(nonce[2:], o.Sequence)
	binary.BigEndian.PutUint16(nonce[5:], o.Source)
	binary.BigEndian.PutUint16(nonce[7:], 0)
	binary.BigEndian.PutUint32(nonce[9:], o.IVIndex)

	plain := make([]byte, 2+len(o.Transport))
	binary.BigEndian.PutUint16(plain[:2], o.Dest)
	copy(plain[2:], o.Transport)

	c, err := newCCM(keys.Encryption, 8)
	if err != nil {
		return nil, err
	}
	enc, err := c.Seal(nonce, plain, nil)
	if err != nil {
		return nil, err
	}

	// Obfuscation: PECB = e(PrivacyKey, 0x00*5 || IV Index || PrivacyRandom[0:7]).
	privacyRandom := enc[:7]
	pecbInput := make([]byte, 16)
	copy(pecbInput[5:9], nonce[9:])
	copy(pecbInput[9:], privacyRandom)
	block, err := aes.NewCipher(keys.Privacy)
	if err != nil {
		return nil, err
	}
	pecb := make([]byte, 16)
	block.Encrypt(pecb, pecbInput)

	hdr := make([]byte, 6)
	hdr[0] = nonce[1]
	copy(hdr[1:4], nonce[2:5])
	binary.BigEndian.PutUint16(hdr[4:], o.Source)
	for i := 0; i < 6; i++ {
		hdr[i] ^= pecb[i]
	}

	pdu := make([]byte, 0, 1+6+len(enc))
	ivi := byte(0)
	if o.IVIndex&1 == 1 {
		ivi = 1
	}
	pdu = append(pdu, ivi<<7|keys.NID)
	pdu = append(pdu, hdr...)
	pdu = append(pdu, enc...)
	return pdu, nil
}

// ---------------------------------------------------------------------------
// Upper transport (access) PDUs
// ---------------------------------------------------------------------------

// UpperTransportOptions parameterises application-key encryption.
type UpperTransportOptions struct {
	AppKey   []byte
	IVIndex  uint32
	Sequence uint32
	Source   uint16
	Dest     uint16
	Access   []byte // opcode + parameters
}

// EncodeUpperTransport encrypts an Access message with the AppKey and returns
// EncAccessMessage||TransMIC (4-byte MIC).
func EncodeUpperTransport(o UpperTransportOptions) ([]byte, error) {
	if len(o.AppKey) != 16 {
		return nil, errors.New("AppKey 必须为 16 字节")
	}
	nonce := make([]byte, 13)
	nonce[0] = 0x01
	nonce[1] = 0x00 // ASZMIC=0 for unsegmented messages
	putUint24(nonce[2:], o.Sequence)
	binary.BigEndian.PutUint16(nonce[5:], o.Source)
	binary.BigEndian.PutUint16(nonce[7:], o.Dest)
	binary.BigEndian.PutUint32(nonce[9:], o.IVIndex)
	c, err := newCCM(o.AppKey, 4)
	if err != nil {
		return nil, err
	}
	return c.Seal(nonce, o.Access, nil)
}

// DecodeUpperTransport decrypts an Upper Transport Access PDU.
func DecodeUpperTransport(appKey []byte, ivIndex, sequence uint32, src, dst uint16, pdu []byte) ([]byte, error) {
	nonce := make([]byte, 13)
	nonce[0] = 0x01
	putUint24(nonce[2:], sequence)
	binary.BigEndian.PutUint16(nonce[5:], src)
	binary.BigEndian.PutUint16(nonce[7:], dst)
	binary.BigEndian.PutUint32(nonce[9:], ivIndex)
	c, err := newCCM(appKey, 4)
	if err != nil {
		return nil, err
	}
	return c.Open(nonce, pdu, nil)
}

// LowerTransportUnsegmented wraps an upper transport PDU in an unsegmented
// lower transport access PDU (SEG=0, AKF=0).
func LowerTransportUnsegmented(upper []byte) []byte {
	out := make([]byte, 1+len(upper))
	// SEG=0, AKF=0, AID=0 (AKF=0 means the AppKey is the device key; for
	// application messages AKF must be 1 and the low 6 bits carry the AID).
	out[0] = 0x00
	copy(out[1:], upper)
	return out
}

// LowerTransportAccess builds an unsegmented Access lower transport PDU with
// the AppKey indicator set.
func LowerTransportAccess(aid byte, upper []byte) []byte {
	out := make([]byte, 1+len(upper))
	out[0] = 0x40 | (aid & 0x3f) // SEG=0, AKF=1, AID
	copy(out[1:], upper)
	return out
}

// Generic OnOff Set opcode (SIG model, opcode 0x8202).
var opGenericOnOffSet = []byte{0x82, 0x02}

// BuildOnOffGet builds the Access message payload for Generic OnOff Get.
func BuildOnOffGet() []byte {
	return []byte{0x82, 0x01}
}

// BuildOnOffSet builds the Access message payload for Generic OnOff Set.
func BuildOnOffSet(on bool, tid byte) []byte {
	state := byte(0)
	if on {
		state = 1
	}
	return append(append([]byte{}, opGenericOnOffSet...), state, tid)
}

// OnOffMessage encrypts a Generic OnOff Set message for a mesh node.
func OnOffMessage(appKey []byte, ivIndex, sequence uint32, src, dst uint16, on bool, tid byte) ([]byte, error) {
	access := BuildOnOffSet(on, tid)
	upper, err := EncodeUpperTransport(UpperTransportOptions{
		AppKey: appKey, IVIndex: ivIndex, Sequence: sequence, Source: src, Dest: dst, Access: access,
	})
	if err != nil {
		return nil, err
	}
	return LowerTransportAccess(meshK4(appKey), upper), nil
}

func putUint24(b []byte, v uint32) {
	b[0] = byte(v >> 16)
	b[1] = byte(v >> 8)
	b[2] = byte(v)
}

var _ = subtle.XORBytes
