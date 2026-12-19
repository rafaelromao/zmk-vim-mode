package main

import (
	"testing"

	"github.com/rafaelromao/zmk-vim-mode/internal/leds"
)

func TestDeviceFilter(t *testing.T) {
	for _, tt := range []struct {
		name      string
		vid, pid  string
		anyVendor bool
		want      deviceFilter
	}{
		{name: "default: zmk keyboards and the universal dongle",
			want: deviceFilter{vid: zmkVendorID, pid: zmkProductID, also: leds.UniversalDongle}},
		{name: "--vid restricts to what was asked",
			vid: "cafe", want: deviceFilter{vid: 0xcafe, pid: zmkProductID}},
		{name: "--pid restricts to what was asked",
			pid: "0001", want: deviceFilter{vid: zmkVendorID, pid: 0x0001}},
		{name: "--any-vendor", anyVendor: true, want: deviceFilter{}},
	} {
		got, err := newDeviceFilter(tt.vid, tt.pid, "", false, tt.anyVendor)
		if err != nil {
			t.Errorf("%s: %v", tt.name, err)
			continue
		}
		if got != tt.want {
			t.Errorf("%s: got %+v, want %+v", tt.name, got, tt.want)
		}
	}
	if _, err := newDeviceFilter("zz", "", "", false, false); err == nil {
		t.Error("a --vid that is not hex must fail")
	}
}
