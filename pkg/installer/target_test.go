package installer

import "testing"

func TestArchName(t *testing.T) {
	cases := map[[2]string]string{
		{"12", "6"}:  "armv6",
		{"12", "9"}:  "armv7",
		{"12", "11"}: "armv7s",
		{"7", "3"}:   "",
		{"12", "x"}:  "",
	}
	for in, want := range cases {
		if got := archName(in[0], in[1]); got != want {
			t.Fatalf("archName(%q,%q) = %q, want %q", in[0], in[1], got, want)
		}
	}
}

func TestValidateTarget(t *testing.T) {
	ok := TargetInfo{ProductType: "iPod1,1", ProductVersion: "3.1.3", CPUArchitecture: "armv6"}
	if err := ok.ValidateTarget(); err != nil {
		t.Fatal(err)
	}
	armv7 := TargetInfo{ProductType: "iPhone3,1", ProductVersion: "6.1.6", CPUArchitecture: "armv7"}
	if err := armv7.ValidateTarget(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []TargetInfo{
		{},
		{ProductType: "iPhone6,1", ProductVersion: "7.0", CPUArchitecture: "armv7"},
		{ProductType: "iPhone5,1", ProductVersion: "6.1.6", CPUArchitecture: "armv7s"},
	} {
		if err := bad.ValidateTarget(); err == nil {
			t.Fatalf("expected %+v to be rejected", bad)
		}
	}
}
