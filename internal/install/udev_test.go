package install

import (
	"os"
	"strings"
	"testing"
)

// The rule ships twice: printed by `install --udev` and as a file in contrib.
// Both have to grant the Universal Dongle, or `doctor` finds no keyboard when
// the keyboard is behind it.
func TestUdevRuleGrantsZMKAndTheUniversalDongle(t *testing.T) {
	contrib, err := os.ReadFile("../../contrib/udev/60-zmk-vim-mode.rules")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`SUBSYSTEM=="hidraw", KERNELS=="0003:1D50:615E.*", TAG+="uaccess"`,
		`SUBSYSTEM=="hidraw", KERNELS=="0003:CAFE:BAF2.*", TAG+="uaccess"`,
		`SUBSYSTEM=="hidraw", ATTRS{idVendor}=="cafe", ATTRS{idProduct}=="baf2", TAG+="uaccess"`,
		`SUBSYSTEM=="input", KERNEL=="event*", ATTRS{id/vendor}=="cafe", ATTRS{id/product}=="baf2", TAG+="uaccess"`,
	} {
		if !strings.Contains(UdevRule, want) {
			t.Errorf("install --udev rule lacks %s", want)
		}
		if !strings.Contains(string(contrib), want) {
			t.Errorf("contrib rule lacks %s", want)
		}
	}
}
