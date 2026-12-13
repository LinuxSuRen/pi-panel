package xiaomi

import (
	"encoding/base64"
	"encoding/binary"
	"testing"
	"time"
)

// Fixed inputs and expected outputs generated independently from the protocol
// description in the task. They pin the exact base64/hash conventions.
const (
	vectorSSecurity = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	vectorNonce     = "AAECAwQFBgcICQoL"
	vectorSigned    = "0iQ2q5G3xk4MTKf+yvY8oglLNZ8QbpSSvdR/786Wm8o="
)

func TestSignNonceVector(t *testing.T) {
	got, err := signNonce(vectorSSecurity, vectorNonce)
	if err != nil {
		t.Fatal(err)
	}
	if got != vectorSigned {
		t.Fatalf("signNonce = %q, want %q", got, vectorSigned)
	}
}

func TestSignatureVector(t *testing.T) {
	params := []Param{
		{Key: "name", Value: "alpha"},
		{Key: "value", Value: "002"},
	}
	got := computeSignature("POST", "/v2/blemesh/ctl_info", vectorSigned, params)
	if want := "DWW2fTGJ/lkY0hBDoxG3f9Zs7HE="; got != want {
		t.Fatalf("signature = %q, want %q", got, want)
	}

	reordered := []Param{params[1], params[0]}
	swapped := computeSignature("POST", "/v2/blemesh/ctl_info", vectorSigned, reordered)
	if want := "TLLBrvQ812ADooH2wBc6A+XRwL4="; swapped != want {
		t.Fatalf("reordered signature = %q, want %q", swapped, want)
	}
	if swapped == got {
		t.Fatal("signature must depend on parameter order")
	}

	upper := computeSignature("post", "/v2/blemesh/ctl_info", vectorSigned, params)
	if upper != got {
		t.Fatal("method must be upper-cased before signing")
	}
}

func TestMakeNonceLayout(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	nonce, err := makeNonce(now)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(nonce)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 12 {
		t.Fatalf("nonce length = %d, want 12", len(raw))
	}
	if got, want := binary.BigEndian.Uint32(raw[8:]), uint32(now.Unix()/60); got != want {
		t.Fatalf("minute = %d, want %d", got, want)
	}
	other, err := makeNonce(now)
	if err != nil {
		t.Fatal(err)
	}
	if other == nonce {
		t.Fatal("random prefix must differ between nonces")
	}
}

func TestRC4DropVector(t *testing.T) {
	key, err := base64.StdEncoding.DecodeString(vectorSigned)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := newRC4Stream(key)
	if err != nil {
		t.Fatal(err)
	}
	got := base64.StdEncoding.EncodeToString(stream.xor([]byte(`{"ok":1}`)))
	if want := "aZ80wzcu6ys="; got != want {
		t.Fatalf("RC4 ciphertext = %q, want %q", got, want)
	}
}

func TestEncryptParamsRoundTrip(t *testing.T) {
	plain := []Param{{Key: "data", Value: `{"ok":1}`}}
	wire, signedNonce, err := encryptParams("POST", "/v2/blemesh/ctl_info", vectorSSecurity, vectorNonce, plain)
	if err != nil {
		t.Fatal(err)
	}
	if signedNonce != vectorSigned {
		t.Fatalf("signedNonce = %q, want %q", signedNonce, vectorSigned)
	}
	if len(wire) != 5 {
		t.Fatalf("wire params = %d, want 5", len(wire))
	}
	// The fixed RC4 vector is for exactly this key/value pair.
	if wire[0].Key != "data" || wire[0].Value != "aZ80wzcu6ys=" {
		t.Fatalf("data param = %+v, want encrypted fixed vector", wire[0])
	}
	if wire[3].Key != "ssecurity" || wire[3].Value != vectorSSecurity {
		t.Fatalf("ssecurity param = %+v", wire[3])
	}
	if wire[4].Key != "_nonce" || wire[4].Value != vectorNonce {
		t.Fatalf("_nonce param = %+v", wire[4])
	}

	wantSig := computeSignature("POST", "/v2/blemesh/ctl_info", signedNonce, wire[:2])
	if wire[2].Key != "signature" || wire[2].Value != wantSig {
		t.Fatalf("signature param = %+v, want %q", wire[2], wantSig)
	}

	key, err := base64.StdEncoding.DecodeString(signedNonce)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := newRC4Stream(key)
	if err != nil {
		t.Fatal(err)
	}
	hashCipher, err := base64.StdEncoding.DecodeString(wire[1].Value)
	if err != nil {
		t.Fatal(err)
	}
	hashPlain := string(stream.xor(hashCipher))
	wantHash := computeSignature("POST", "/v2/blemesh/ctl_info", signedNonce, plain)
	if hashPlain != wantHash {
		t.Fatalf("rc4_hash__ = %q, want %q", hashPlain, wantHash)
	}
}

func TestDecryptResponsePlainAndEncrypted(t *testing.T) {
	plain := stripJSONPrefix([]byte("&&&START&&&{\"code\":0}"))
	got, err := decryptResponse(vectorSigned, []byte("&&&START&&&{\"code\":0}"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(plain) {
		t.Fatalf("plain response = %q, want %q", got, plain)
	}

	key, err := base64.StdEncoding.DecodeString(vectorSigned)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := newRC4Stream(key)
	if err != nil {
		t.Fatal(err)
	}
	cipher := base64.StdEncoding.EncodeToString(stream.xor([]byte("&&&START&&&{\"code\":0,\"result\":{}}")))
	decrypted, err := decryptResponse(vectorSigned, []byte(cipher))
	if err != nil {
		t.Fatal(err)
	}
	if string(decrypted) != `{"code":0,"result":{}}` {
		t.Fatalf("decrypted response = %q", decrypted)
	}
}

func TestEncodeParamsPreservesOrder(t *testing.T) {
	got := encodeParams([]Param{
		{Key: "z", Value: "1"},
		{Key: "a", Value: "x y+z"},
	})
	if want := "z=1&a=x+y%2Bz"; got != want {
		t.Fatalf("encodeParams = %q, want %q", got, want)
	}
}
