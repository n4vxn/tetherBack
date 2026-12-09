package installer

import "testing"

func TestArchName(t *testing.T) {
	cases := map[[2]string]string{
		{"12", "6"}:       "armv6",
		{"12", "9"}:       "armv7",
		{"12", "10"}:      "armv7f",
		{"12", "11"}:      "armv7s",
		{"12", "12"}:      "armv7k",
		{"16777228", "0"}: "arm64",
		{"7", "3"}:        "",
		{"12", "x"}:       "",
	}
	for in, want := range cases {
		if got := archName(in[0], in[1]); got != want {
			t.Fatalf("archName(%q,%q) = %q, want %q", in[0], in[1], got, want)
		}
	}
}

func TestValidateTarget(t *testing.T) {
	ok := []TargetInfo{
		{ProductType: "iPod1,1", ProductVersion: "3.1.3", CPUArchitecture: "armv6"},
		{ProductType: "iPhone3,1", ProductVersion: "6.1.6", CPUArchitecture: "armv7"},
		{ProductType: "iPhone4,1", ProductVersion: "9.3.6", CPUArchitecture: "armv7"},
		{ProductType: "iPhone5,1", ProductVersion: "9.3.6", CPUArchitecture: "armv7s"},
		{ProductType: "iPad2,2", ProductVersion: "9.3.6", CPUArchitecture: "armv7f"},
		{ProductType: "iPod5,1", ProductVersion: "9.3.5", CPUArchitecture: "armv7"},
	}
	for _, info := range ok {
		if err := info.ValidateTarget(); err != nil {
			t.Fatalf("expected %+v to pass: %v", info, err)
		}
	}
	bad := []TargetInfo{
		{},
		{ProductType: "iPhone2,1", ProductVersion: "3.0", CPUArchitecture: "armv7"},
		{ProductType: "iPhone6,1", ProductVersion: "10.0", CPUArchitecture: "armv7"},
		{ProductType: "iPhone6,1", ProductVersion: "9.3.6", CPUArchitecture: "arm64"},
		{ProductType: "iPhone6,1", ProductVersion: "9.3.6", CPUArchitecture: "arm64e"},
		{ProductType: "Watch1,1", ProductVersion: "3.2", CPUArchitecture: "armv7k"},
		{ProductType: "iPhone5,1", ProductVersion: "not-a-version", CPUArchitecture: "armv7s"},
	}
	for _, info := range bad {
		if err := info.ValidateTarget(); err == nil {
			t.Fatalf("expected %+v to be rejected", info)
		}
	}
}
