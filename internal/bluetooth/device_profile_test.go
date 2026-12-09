package bluetooth

import "testing"

func TestDeviceProfileForName(t *testing.T) {
	tests := []struct {
		name       string
		product    string
		confidence string
	}{
		{name: "  ewd104-bt58pa ", product: "EWD104-BT58 系列低功耗 iBeacon 蓝牙信标", confidence: "name_match"},
		{name: "MOBIKE", product: "共享单车智能锁（推测）", confidence: "inferred"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			profile, err := DeviceProfileForName(tt.name)
			if err != nil {
				t.Fatal(err)
			}
			if profile == nil {
				t.Fatal("expected a matching profile")
			}
			if profile.Product != tt.product || profile.Confidence != tt.confidence {
				t.Fatalf("profile = %#v", profile)
			}
			if len(profile.Sources) == 0 {
				t.Fatal("expected a source reference")
			}
		})
	}

	profile, err := DeviceProfileForName("not-in-catalog")
	if err != nil {
		t.Fatal(err)
	}
	if profile != nil {
		t.Fatalf("unexpected profile: %#v", profile)
	}
}
