package bluetooth

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestAirConditionerFrames(t *testing.T) {
	query := acQuery()
	wantQuery, _ := hex.DecodeString("aa17ac00000000000003412100ff03ff000200000001")
	if !bytes.Equal(query[:len(query)-2], wantQuery) || acCRC(query[10:len(query)-2]) != query[len(query)-2] || negativeSum(query[1:]) != 0 {
		t.Fatalf("invalid query: %x", query)
	}
	frame, _ := hex.DecodeString("aa2aac00000000000803c0004a667f7f000000080068ff0e0000000000000000000058020000000001c712")
	status, err := parseACStatus(frame)
	if err != nil || status.power {
		t.Fatalf("status: %+v, %v", status, err)
	}
	control, err := acPowerFrame(status, true)
	if err != nil {
		t.Fatal(err)
	}
	if control[11] != 3 || control[12] != 0x4a || control[13] != 0x66 ||
		control[14] != 0x7f || control[15] != 0x7f || control[17] != 0x30 ||
		control[19] != 8 || control[28] != 0x0e ||
		acCRC(control[10:len(control)-2]) != control[len(control)-2] || negativeSum(control[1:]) != 0 {
		t.Fatalf("control did not preserve settings: %x", control)
	}
	frame[len(frame)-1] ^= 1
	if _, err := parseACStatus(frame); err == nil {
		t.Fatal("accepted corrupt status")
	}
}

func TestAirConditionerRejectsUnrestorableSettings(t *testing.T) {
	frame, _ := hex.DecodeString("aa2aac00000000000803c0004a667f7f000000080068ff0e0000000000000000000058020000000001c712")
	status, err := parseACStatus(frame)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []int{4, 5, 8, 9, 10} {
		copyStatus := acStatus{data: append([]byte(nil), status.data...)}
		if field == 4 || field == 5 {
			copyStatus.data[field] = 0x80
		} else {
			copyStatus.data[field] |= 1
		}
		if _, err := acPowerFrame(copyStatus, true); err == nil {
			t.Errorf("accepted unpreservable setting at status offset %d", field)
		}
	}
}
