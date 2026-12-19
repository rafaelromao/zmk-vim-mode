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
		`SUBSYSTEM=="hidraw", DEVPATH=="*/0003:CAFE:BAF2.*", ATTRS{bInterfaceNumber}=="00", TAG+="uaccess"`,
		`SUBSYSTEM=="input", KERNEL=="event*", ATTRS{id/vendor}=="cafe", ATTRS{id/product}=="baf2", TAG+="uaccess"`,
	} {
		if !strings.Contains(UdevRule, want) {
			t.Errorf("install --udev rule lacks %s", want)
		}
		if !strings.Contains(string(contrib), want) {
			t.Errorf("contrib rule lacks %s", want)
		}
	}
	// The dongle's settings are on its second interface, which the daemon never
	// writes: no rule may open its hidraw nodes without naming the interface.
	for _, rules := range []string{UdevRule, string(contrib)} {
		for _, line := range strings.Split(rules, "\n") {
			dongle := strings.Contains(strings.ToLower(line), "cafe") && strings.HasPrefix(line, `SUBSYSTEM=="hidraw"`)
			if dongle && !strings.Contains(line, `ATTRS{bInterfaceNumber}=="00"`) {
				t.Errorf("grants every hidraw interface of the dongle: %s", line)
			}
		}
	}
}
