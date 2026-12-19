//go:build linux

package linux

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/rafaelromao/zmk-vim-mode/internal/leds"
)

func keyboard(vid, pid uint16) *evdevDev {
	return &evdevDev{
		id:      inputID{Vendor: vid, Product: pid},
		name:    "test keyboard",
		ledBits: 1<<ledNumL | 1<<ledCapsL | 1<<ledScrollL | 1<<ledCompose | 1<<ledKana,
	}
}

func TestMatchesTheExtraDevice(t *testing.T) {
	b := New(slog.Default(), Filter{VID: 0x1d50, PID: 0x615e, Also: leds.UniversalDongle, RequireCodeLEDs: true})
	for _, c := range []struct {
		name     string
		vid, pid uint16
		want     bool
	}{
		{"zmk keyboard", 0x1d50, 0x615e, true},
		{"universal dongle", 0xcafe, 0xbaf2, true},
		{"ordinary keyboard", 0x060b, 0x700a, false},
		{"dongle vendor, other product", 0xcafe, 0x0001, false},
	} {
		if why, ok := b.matches(keyboard(c.vid, c.pid)); ok != c.want {
			t.Errorf("%s: matched=%v (%s), want %v", c.name, ok, why, c.want)
		}
	}
}

func TestAnExplicitIDDrivesThatDeviceOnly(t *testing.T) {
	b := New(slog.Default(), Filter{VID: 0x1d50, PID: 0x615e, RequireCodeLEDs: true})
	if _, ok := b.matches(keyboard(0xcafe, 0xbaf2)); ok {
		t.Error("the dongle matched a filter that does not name it")
	}
}

func TestTheExtraDeviceStillNeedsTheCodeLEDs(t *testing.T) {
	b := New(slog.Default(), Filter{VID: 0x1d50, PID: 0x615e, Also: leds.UniversalDongle, RequireCodeLEDs: true})
	bare := keyboard(0xcafe, 0xbaf2)
	bare.ledBits = 1<<ledNumL | 1<<ledCapsL
	if _, ok := b.matches(bare); ok {
		t.Error("matched without Compose, Kana and Scroll Lock")
	}
}

// The hidraw write carries the report id the device itself declares.
func TestWriteUsesTheDevicesReportID(t *testing.T) {
	dir := t.TempDir()
	node := func(name string) *os.File {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	ev := keyboard(0xcafe, 0xbaf2)
	ev.f = node("event")
	hidraw := node("hidraw")
	b := New(slog.Default(), Filter{})
	b.devs["k"] = &dev{ev: ev, hidraw: hidraw, reportID: 0x62}

	if err := b.Write("k", 7); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(hidraw.Name())
	if err != nil {
		t.Fatal(err)
	}
	// Code 7 is Compose, Kana and Scroll Lock: bits 3, 4 and 2.
	if len(got) != 2 || got[0] != 0x62 || got[1] != 0x1c {
		t.Errorf("wrote % x, want 62 1c", got)
	}
}

func TestHidrawReportIDComesFromSysfs(t *testing.T) {
	hidDir := t.TempDir()
	if _, ok := reportIDOf(hidDir); ok {
		t.Error("a device without a descriptor must not be written through hidraw")
	}
	desc := []byte{0x05, 0x01, 0x09, 0x06, 0xa1, 0x01, 0x85, 0x62, 0x05, 0x08,
		0x19, 0x01, 0x29, 0x05, 0x75, 0x01, 0x95, 0x05, 0x91, 0x02, 0xc0}
	if err := os.WriteFile(filepath.Join(hidDir, "report_descriptor"), desc, 0o444); err != nil {
		t.Fatal(err)
	}
	if id, ok := reportIDOf(hidDir); !ok || id != 0x62 {
		t.Errorf("got %#x ok=%v, want 0x62", id, ok)
	}
}
