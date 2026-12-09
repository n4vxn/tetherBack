package main

import "testing"

func TestParseOnOff(t *testing.T) {
	for _, v := range []string{"on", "TRUE", "yes", "1"} {
		got, err := parseOnOff(v)
		if err != nil || !got {
			t.Fatalf("parseOnOff(%q) = %v, %v", v, got, err)
		}
	}
	for _, v := range []string{"off", "False", "no", "0"} {
		got, err := parseOnOff(v)
		if err != nil || got {
			t.Fatalf("parseOnOff(%q) = %v, %v", v, got, err)
		}
	}
	if _, err := parseOnOff("maybe"); err == nil {
		t.Fatal("expected an error")
	}
}
