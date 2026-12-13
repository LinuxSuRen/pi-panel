package xiaomi

import (
	"bytes"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// rc4Drop is the number of RC4 keystream bytes discarded before encrypting
// the first value. Xiaomi's ENCRYPT-RC4 transport uses the same convention
// for request values and for encrypted responses.
const rc4Drop = 1024

// Param is one ordered form parameter. The cloud signature covers parameters
// in the order given by the caller, so the wire form is built from a slice
// rather than from a map.
type Param struct {
	Key   string
	Value string
}

// makeNonce builds the per-request nonce: 8 random bytes followed by the
// current minute as a big-endian uint32, base64 encoded.
func makeNonce(now time.Time) (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:8]); err != nil {
		return "", fmt.Errorf("生成随机 nonce 失败: %w", err)
	}
	binary.BigEndian.PutUint32(raw[8:], uint32(now.Unix()/60))
	return base64.StdEncoding.EncodeToString(raw[:]), nil
}

// signNonce returns base64(sha256(base64decode(ssecurity) || base64decode(nonce))).
func signNonce(ssecurity, nonce string) (string, error) {
	if ssecurity == "" {
		return "", errors.New("ssecurity 为空")
	}
	secret, err := base64.StdEncoding.DecodeString(ssecurity)
	if err != nil {
		return "", fmt.Errorf("ssecurity 不是合法的 base64: %w", err)
	}
	nonceRaw, err := base64.StdEncoding.DecodeString(nonce)
	if err != nil {
		return "", fmt.Errorf("nonce 不是合法的 base64: %w", err)
	}
	h := sha256.New()
	h.Write(secret)
	h.Write(nonceRaw)
	return base64.StdEncoding.EncodeToString(h.Sum(nil)), nil
}

// computeSignature returns
// base64(sha1(METHOD & path & k1=v1 & k2=v2 & signedNonce)).
// The parameters are consumed in slice order and are not sorted.
func computeSignature(method, path, signedNonce string, params []Param) string {
	var b strings.Builder
	b.WriteString(strings.ToUpper(method))
	b.WriteByte('&')
	b.WriteString(path)
	for _, p := range params {
		b.WriteByte('&')
		b.WriteString(p.Key)
		b.WriteByte('=')
		b.WriteString(p.Value)
	}
	b.WriteByte('&')
	b.WriteString(signedNonce)
	sum := sha1.Sum([]byte(b.String()))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// rc4Stream is a standard RC4 keystream with the state advanced past the
// first 1024 bytes.
type rc4Stream struct {
	s [256]byte
	i byte
	j byte
}

func newRC4Stream(key []byte) (*rc4Stream, error) {
	if len(key) == 0 {
		return nil, errors.New("RC4 密钥为空")
	}
	r := &rc4Stream{}
	for i := 0; i < 256; i++ {
		r.s[i] = byte(i)
	}
	var j byte
	for i := 0; i < 256; i++ {
		j += r.s[i] + key[i%len(key)]
		r.s[i], r.s[j] = r.s[j], r.s[i]
	}
	for n := 0; n < rc4Drop; n++ {
		r.i++
		r.j += r.s[r.i]
		r.s[r.i], r.s[r.j] = r.s[r.j], r.s[r.i]
	}
	return r, nil
}

func (r *rc4Stream) xor(data []byte) []byte {
	out := make([]byte, len(data))
	for n, b := range data {
		r.i++
		r.j += r.s[r.i]
		r.s[r.i], r.s[r.j] = r.s[r.j], r.s[r.i]
		out[n] = b ^ r.s[r.s[r.i]+r.s[r.j]]
	}
	return out
}

// encryptParams signs and encrypts request parameters. The returned slice is
// the exact ordered form payload; signedNonce is needed again to decrypt the
// matching response.
func encryptParams(method, path, ssecurity, nonce string, params []Param) ([]Param, string, error) {
	signed, err := signNonce(ssecurity, nonce)
	if err != nil {
		return nil, "", err
	}
	key, err := base64.StdEncoding.DecodeString(signed)
	if err != nil {
		return nil, "", fmt.Errorf("signedNonce 不是合法的 base64: %w", err)
	}
	plain := make([]Param, 0, len(params)+1)
	plain = append(plain, params...)
	plain = append(plain, Param{Key: "rc4_hash__", Value: computeSignature(method, path, signed, params)})

	encrypted := make([]Param, 0, len(plain)+3)
	for _, p := range plain {
		stream, err := newRC4Stream(key)
		if err != nil {
			return nil, "", err
		}
		cipher := stream.xor([]byte(p.Value))
		encrypted = append(encrypted, Param{
			Key:   p.Key,
			Value: base64.StdEncoding.EncodeToString(cipher),
		})
	}
	encrypted = append(encrypted,
		Param{Key: "signature", Value: computeSignature(method, path, signed, encrypted)},
		Param{Key: "ssecurity", Value: ssecurity},
		Param{Key: "_nonce", Value: nonce},
	)
	return encrypted, signed, nil
}

// encodeParams renders the ordered parameters as a form body. Keys are percent
// encoded but never sorted: the signature covers this exact order.
func encodeParams(params []Param) string {
	var b strings.Builder
	for i, p := range params {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(url.QueryEscape(p.Key))
		b.WriteByte('=')
		b.WriteString(url.QueryEscape(p.Value))
	}
	return b.String()
}

// stripJSONPrefix removes the defensive "&&&START&&&" marker that Xiaomi
// account endpoints prepend to some JSON bodies.
func stripJSONPrefix(raw []byte) []byte {
	trimmed := bytes.TrimSpace(raw)
	const prefix = "&&&START&&&"
	if bytes.HasPrefix(trimmed, []byte(prefix)) {
		trimmed = bytes.TrimSpace(trimmed[len(prefix):])
	}
	return trimmed
}

// decryptResponse accepts either plain JSON or a base64 RC4 payload encrypted
// with the signedNonce of the request that produced it.
func decryptResponse(signedNonce string, raw []byte) ([]byte, error) {
	trimmed := stripJSONPrefix(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("云端返回了空响应")
	}
	if trimmed[0] == '{' || trimmed[0] == '[' {
		return trimmed, nil
	}
	cipher, err := base64.StdEncoding.DecodeString(string(trimmed))
	if err != nil {
		return nil, fmt.Errorf("云端响应不是合法的 JSON 或 base64: %w", err)
	}
	key, err := base64.StdEncoding.DecodeString(signedNonce)
	if err != nil {
		return nil, fmt.Errorf("signedNonce 不是合法的 base64: %w", err)
	}
	stream, err := newRC4Stream(key)
	if err != nil {
		return nil, err
	}
	plain := stripJSONPrefix(stream.xor(cipher))
	if len(plain) == 0 {
		return nil, errors.New("RC4 解密后响应为空")
	}
	return plain, nil
}
