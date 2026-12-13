package xiaomi

import (
	"crypto/aes"
	"crypto/subtle"
	"encoding/binary"
	"errors"
)

// ccm implements the CCM AEAD mode (RFC 3610) as used by Bluetooth Mesh:
// 13-byte nonce, L=2 (16-bit length field), configurable tag size.
type ccm struct {
	block   cipherBlock
	tagSize int
}

type cipherBlock interface {
	Encrypt(dst, src []byte)
}

func newCCM(key []byte, tagSize int) (*ccm, error) {
	if tagSize != 4 && tagSize != 8 {
		return nil, errors.New("不支持的 CCM tag 长度")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return &ccm{block: block, tagSize: tagSize}, nil
}

// Seal returns ciphertext||tag for the given 13-byte nonce.
func (c *ccm) Seal(nonce, plain, aad []byte) ([]byte, error) {
	if len(nonce) != 13 {
		return nil, errors.New("CCM nonce 必须为 13 字节")
	}
	if len(plain) > 0xffff {
		return nil, errors.New("CCM 明文过长")
	}
	var b0 [16]byte
	b0[0] = byte(8*((c.tagSize-2)/2)) | 0x01 // Adata bit set below, L'=1
	if len(aad) > 0 {
		b0[0] |= 0x40
	}
	copy(b0[1:14], nonce)
	binary.BigEndian.PutUint16(b0[14:], uint16(len(plain)))

	var mac [16]byte
	c.block.Encrypt(mac[:], b0[:])

	if len(aad) > 0 {
		var hdr [2]byte
		binary.BigEndian.PutUint16(hdr[:], uint16(len(aad)))
		c.macBlocks(&mac, hdr[:])
		c.macBlocks(&mac, aad)
	}
	c.macBlocks(&mac, plain)

	// S0 = E(key, flags=1 || nonce || 0)
	var ctr [16]byte
	ctr[0] = 1
	copy(ctr[1:14], nonce)
	var s0 [16]byte
	c.block.Encrypt(s0[:], ctr[:])
	tag := make([]byte, c.tagSize)
	for i := 0; i < c.tagSize; i++ {
		tag[i] = mac[i] ^ s0[i]
	}

	out := make([]byte, len(plain)+c.tagSize)
	stream := make([]byte, len(plain))
	var ks [16]byte
	for off, i := 0, 1; off < len(plain); off, i = off+16, i+1 {
		binary.BigEndian.PutUint16(ctr[14:], uint16(i))
		c.block.Encrypt(ks[:], ctr[:])
		n := len(plain) - off
		if n > 16 {
			n = 16
		}
		copy(stream[off:], ks[:n])
	}
	subtle.XORBytes(out, plain, stream)
	copy(out[len(plain):], tag)
	return out, nil
}

// Open verifies and decrypts ciphertext||tag.
func (c *ccm) Open(nonce, sealed, aad []byte) ([]byte, error) {
	if len(sealed) < c.tagSize {
		return nil, errors.New("CCM 密文过短")
	}
	plain := make([]byte, len(sealed)-c.tagSize)
	// Re-seal the plaintext to verify the tag (CCM is symmetric in cost here).
	return c.openRaw(nonce, sealed, aad, plain)
}

func (c *ccm) openRaw(nonce, sealed, aad, plain []byte) ([]byte, error) {
	body := sealed[:len(sealed)-c.tagSize]
	tag := sealed[len(sealed)-c.tagSize:]

	if len(plain) != len(body) {
		plain = make([]byte, len(body))
	}
	var ctr [16]byte
	ctr[0] = 1
	copy(ctr[1:14], nonce)
	var ks [16]byte
	for i := 0; i*16 < len(body); i++ {
		binary.BigEndian.PutUint16(ctr[14:], uint16(i+1))
		c.block.Encrypt(ks[:], ctr[:])
		n := len(body) - i*16
		if n > 16 {
			n = 16
		}
		subtle.XORBytes(plain[i*16:i*16+n], body[i*16:i*16+n], ks[:n])
	}
	// Verify: recompute tag over plaintext.
	expected, err := c.Seal(nonce, plain, aad)
	if err != nil {
		return nil, err
	}
	expectTag := expected[len(expected)-c.tagSize:]
	if subtle.ConstantTimeCompare(expectTag, tag) != 1 {
		return nil, errors.New("CCM 校验失败")
	}
	return plain, nil
}

func (c *ccm) macBlocks(mac *[16]byte, data []byte) {
	for len(data) > 0 {
		var blk [16]byte
		n := copy(blk[:], data)
		data = data[n:]
		for i := 0; i < 16; i++ {
			blk[i] ^= mac[i]
		}
		c.block.Encrypt(mac[:], blk[:])
	}
}
