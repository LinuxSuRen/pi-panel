package xiaomi

import (
	"encoding/hex"
	"testing"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("bad hex %q: %v", s, err)
	}
	return b
}

// Sample data from the Mesh Profile specification (section 8.1–8.3).
func TestMeshSecurityVectors(t *testing.T) {
	// s1("test")
	if got := hex.EncodeToString(meshS1([]byte("test"))); got != "b73cefbd641ef2ea598c2b6efb62f79c" {
		t.Errorf("s1 = %s", got)
	}
	// k1
	n := mustHex(t, "3216d1509884b533248541792b877f98")
	salt := mustHex(t, "2ba14ffa0df84a2831938d57d276cab4")
	p := mustHex(t, "5a09d60797eeb4478aada59db3352a0d")
	if got := hex.EncodeToString(meshK1(n, salt, p)); got != "f6ed15a8934afbe7d83e8dcb57fcf5d7" {
		t.Errorf("k1 = %s", got)
	}
	// k2 (managed flooding)
	netKey := mustHex(t, "f7a2a44f8e8a8029064f173ddc1e2b00")
	keys := meshK2(netKey, []byte{0x00})
	if keys.NID != 0x7f {
		t.Errorf("NID = %#x, want 0x7f", keys.NID)
	}
	if got := hex.EncodeToString(keys.Encryption); got != "9f589181a0f50de73c8070c7a6d27f46" {
		t.Errorf("EncryptionKey = %s", got)
	}
	if got := hex.EncodeToString(keys.Privacy); got != "4c715bd4a64b938f99b453351653124f" {
		t.Errorf("PrivacyKey = %s", got)
	}
	// k3
	if got := hex.EncodeToString(meshK3(netKey)); got != "ff046958233db014" {
		t.Errorf("k3 = %s", got)
	}
	// k4
	appKey := mustHex(t, "3216d1509884b533248541792b877f98")
	if got := meshK4(appKey); got != 0x38 {
		t.Errorf("AID = %#x, want 0x38", got)
	}
}

func TestEncodeNetworkPDUMatchesSpecSample(t *testing.T) {
	// Message #2: Friend Offer from the Mesh Profile sample data.
	netKey := mustHex(t, "7dd7364cd842ad18c17c2b820c84c3d6")
	lower := mustHex(t, "04320308ba072f")
	pdu, err := EncodeNetworkPDU(NetworkPDUOptions{
		NetKey:    netKey,
		IVIndex:   0x12345678,
		CTL:       true,
		TTL:       0,
		Sequence:  0x014820,
		Source:    0x2345,
		Dest:      0x1201,
		Transport: lower,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "68d4c826296d7979d7dbc0c9b4d43eebec129d20a620d01e"
	if got := hex.EncodeToString(pdu); got != want {
		t.Fatalf("NetworkPDU = %s\nwant %s", got, want)
	}
	keys := meshK2(netKey, []byte{0x00})
	if hex.EncodeToString(keys.Encryption) != "0953fa93e7caac9638f58820220a398e" {
		t.Errorf("EncryptionKey = %x", keys.Encryption)
	}
	if hex.EncodeToString(keys.Privacy) != "8b84eedec100067d670971dd2aa700cf" {
		t.Errorf("PrivacyKey = %x", keys.Privacy)
	}
}

func TestOnOffMessageRoundTrip(t *testing.T) {
	appKey := mustHex(t, "63964771734fbd76e3b40519d1d94a48")
	ivIndex := uint32(0x12345678)
	seq := uint32(0x000102)
	src := uint16(0x7d00)
	dst := uint16(0x0005)

	access := BuildOnOffSet(true, 0x42)
	upper, err := EncodeUpperTransport(UpperTransportOptions{
		AppKey: appKey, IVIndex: ivIndex, Sequence: seq, Source: src, Dest: dst, Access: access,
	})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := DecodeUpperTransport(appKey, ivIndex, seq, src, dst, upper)
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(plain); got != hex.EncodeToString(access) {
		t.Fatalf("round trip = %s, want %s", got, hex.EncodeToString(access))
	}
	if len(upper) != len(access)+4 {
		t.Fatalf("upper transport length = %d", len(upper))
	}
	// Wrong key must fail authentication.
	bad := mustHex(t, "63964771734fbd76e3b40519d1d94a49")
	if _, err := DecodeUpperTransport(bad, ivIndex, seq, src, dst, upper); err == nil {
		t.Fatal("expected authentication failure with wrong AppKey")
	}
}

func TestCCMRejectsTampered(t *testing.T) {
	key := make([]byte, 16)
	nonce := make([]byte, 13)
	c, err := newCCM(key, 8)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := c.Seal(nonce, []byte("hello mesh"), nil)
	if err != nil {
		t.Fatal(err)
	}
	sealed[0] ^= 0xff
	if _, err := c.Open(nonce, sealed, nil); err == nil {
		t.Fatal("expected tamper detection")
	}
}
