package leds

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

func descriptor(t *testing.T, text string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.Join(strings.Fields(text), ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The keyboard collection of a ZMK board built with CONFIG_ZMK_HID_INDICATORS:
// report id 1, five LED bits, three of padding.
const zmkKeyboard = `05 01 09 06 a1 01 85 01
	05 07 19 e0 29 e7 15 00 25 01 75 01 95 08 81 02
	05 07 75 08 95 01 81 03
	05 08 19 01 29 05 75 01 95 05 91 02
	05 08 75 03 95 01 91 03
	05 07 15 00 26 ff 00 19 00 29 ff 75 08 95 06 81 00 c0`

// The keyboard collection the Universal Dongle declares, as read from
// /sys/class/hidraw/*/device/report_descriptor: the LEDs are a report of their
// own, id 0x62.
const dongleKeyboard = `05 01 09 06 a1 01 85 02
	05 07 19 e0 29 e7 15 00 25 01 75 01 95 08 81 02
	19 04 29 73 95 70 81 02 19 87 29 8b 95 05 81 02
	09 90 09 91 95 02 81 02 95 01 81 03
	85 62 05 08 95 05 19 01 29 05 91 02 95 01 75 03 91 03 c0`

func TestLEDReportIDIsReadFromTheDescriptor(t *testing.T) {
	for _, c := range []struct {
		name string
		desc string
		want uint8
	}{
		{"zmk", zmkKeyboard, 0x01},
		{"universal dongle", dongleKeyboard, 0x62},
		{"unnumbered boot keyboard", `05 01 09 06 a1 01 05 08 19 01 29 05 75 01 95 05 91 02 75 03 95 01 91 03 c0`, 0},
		{"usages listed one by one", `05 01 09 06 a1 01 85 07 05 08 09 01 09 02 09 03 09 04 09 05 75 01 95 05 91 02 c0`, 7},
	} {
		got, ok := LEDReportID(descriptor(t, c.desc))
		if !ok || got != c.want {
			t.Errorf("%s: got %#x ok=%v, want %#x", c.name, got, ok, c.want)
		}
	}
}

// The daemon writes one byte with Num Lock in bit 0 through Kana in bit 4. A
// report laid out any other way must not be written that way.
func TestLEDReportIDRefusesOtherLayouts(t *testing.T) {
	for _, c := range []struct{ name, desc string }{
		{"no output report", `05 01 09 06 a1 01 85 01 05 07 19 e0 29 e7 75 01 95 08 81 02 c0`},
		{"num and caps only", `05 01 09 06 a1 01 85 01 05 08 19 01 29 02 75 01 95 02 91 02 c0`},
		{"leds not at bit 0", `05 01 09 06 a1 01 85 01 05 08 75 03 95 01 91 03 19 01 29 05 75 01 95 05 91 02 c0`},
		{"report longer than one byte", `05 01 09 06 a1 01 85 01 05 08 19 01 29 05 75 01 95 05 91 02 75 0b 95 01 91 03 c0`},
		{"truncated", `05 01 09 06 a1 01 85`},
		{"empty", ``},
	} {
		if got, ok := LEDReportID(descriptor(t, c.desc)); ok {
			t.Errorf("%s: accepted with report id %#x", c.name, got)
		}
	}
}

func TestKnownDeviceIDs(t *testing.T) {
	if ZMKKeyboard != (ID{0x1d50, 0x615e}) || UniversalDongle != (ID{0xcafe, 0xbaf2}) {
		t.Fatalf("ids changed: zmk %04x dongle %04x", ZMKKeyboard, UniversalDongle)
	}
	if !UniversalDongle.Is(0xcafe, 0xbaf2) || UniversalDongle.Is(0x1d50, 0x615e) {
		t.Error("Is does not compare both ids")
	}
	if (ID{}).Is(0, 0) {
		t.Error("the zero ID stands for no device and must match nothing")
	}
}

// Where the OS does not list a device's LED elements (macOS before Input
// Monitoring is granted), the report id has to be assumed.
func TestFallbackReportID(t *testing.T) {
	if got := FallbackReportID(0x1d50, 0x615e); got != 0x01 {
		t.Errorf("zmk: %#x", got)
	}
	if got := FallbackReportID(0xcafe, 0xbaf2); got != 0x62 {
		t.Errorf("universal dongle: %#x", got)
	}
}

// A raw output report sent over USB starts with its report id. Without it the
// dongle takes the LED byte for the id, and ZMK over USB rejects the length.
func TestOutputReport(t *testing.T) {
	for _, c := range []struct {
		name      string
		transport string
		id        uint8
		want      []byte
	}{
		{"universal dongle", "usb", 0x62, []byte{0x62, 0x1c}},
		{"zmk over usb", "usb", 0x01, []byte{0x01, 0x1c}},
		{"zmk over bluetooth", "bluetooth", 0x01, []byte{0x1c}},
		{"unnumbered", "usb", 0, []byte{0x1c}},
	} {
		if got := OutputReport(c.transport, c.id, 0x1c); !bytes.Equal(got, c.want) {
			t.Errorf("%s: got % x, want % x", c.name, got, c.want)
		}
	}
}

// The dongle has a second interface, for its settings, under the same ids. No
// LED report may be written to it.
func TestOnlyTheDonglesKeyboardInterfaceIsDrivable(t *testing.T) {
	for _, c := range []struct {
		name     string
		id       ID
		keyboard bool
		want     bool
	}{
		{"dongle keyboard", UniversalDongle, true, true},
		{"dongle settings interface", UniversalDongle, false, false},
		{"zmk keyboard", ZMKKeyboard, true, true},
		{"zmk, usage not reported", ZMKKeyboard, false, true},
	} {
		if got := Drivable(c.id.VID, c.id.PID, c.keyboard); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
