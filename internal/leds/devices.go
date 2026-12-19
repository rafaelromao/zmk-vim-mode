package leds

// ID is a USB or Bluetooth vendor and product id pair. The zero ID stands for
// no device.
type ID struct{ VID, PID uint16 }

// Is reports whether vid and pid are this device's.
func (id ID) Is(vid, pid uint16) bool {
	return id != ID{} && id.VID == vid && id.PID == pid
}

var (
	// ZMKKeyboard is ZMK's default, shared by every stock ZMK board.
	ZMKKeyboard = ID{0x1d50, 0x615e}
	// UniversalDongle is the id of the Universal Dongle (HID Remapper's). A
	// keyboard paired with the dongle is seen by the computer only as this
	// device; the dongle passes the LED report on to the keyboard.
	UniversalDongle = ID{0xcafe, 0xbaf2}
)

// Drivable reports whether a device picked by its ids is one to write LED
// reports to. The Universal Dongle has a second, vendor-defined interface for
// its settings under the same ids, so only its keyboard interface is. keyboard
// is whether the interface has the Generic Desktop Keyboard usage.
func Drivable(vid, pid uint16, keyboard bool) bool {
	return keyboard || !UniversalDongle.Is(vid, pid)
}

// The report id of the LED output report: ZMK's, and the dongle's.
const (
	zmkLEDReportID    = 0x01
	dongleLEDReportID = 0x62
)

// FallbackReportID is the report id to assume where the system does not list
// the device's LED elements.
func FallbackReportID(vid, pid uint16) uint8 {
	if UniversalDongle.Is(vid, pid) {
		return dongleLEDReportID
	}
	return zmkLEDReportID
}

// OutputReport is the buffer for writing bits as a raw output report where the
// system sends it as given. Over USB a numbered report starts with its id;
// Bluetooth carries the id out of band, so the byte goes alone.
func OutputReport(transport string, id, bits uint8) []byte {
	if transport == "usb" && id != 0 {
		return []byte{id, bits}
	}
	return []byte{bits}
}

// HID report descriptor items (HID 1.11, section 6.2.2), prefix without size.
const (
	itemUsagePage   = 0x04
	itemReportSize  = 0x74
	itemReportID    = 0x84
	itemReportCount = 0x94
	itemUsage       = 0x08
	itemUsageMin    = 0x18
	itemUsageMax    = 0x28
	itemInput       = 0x80
	itemOutput      = 0x90
	itemCollection  = 0xa0
	itemFeature     = 0xb0
	longItem        = 0xfe

	pageLED       = 0x08
	ledNumLockID  = 0x01
	ledKanaID     = 0x05
	mainConstant  = 0x01
	ledReportBits = 8
)

// LEDReportID returns the report id (0 for an unnumbered report) of the output
// report that carries the keyboard LEDs the way the protocol writes them: one
// byte, Num Lock in bit 0 through Kana in bit 4. ok is false when the
// descriptor has no such report, and then nothing should be written as one.
func LEDReportID(descriptor []byte) (id uint8, ok bool) {
	var (
		page, size, count uint32
		report            uint8
		usages            []uint32
		min, max          uint32
		bits              = map[uint8]uint32{} // output bits so far, per report id
		found             = map[uint8]bool{}
		order             []uint8
	)
	for i := 0; i < len(descriptor); {
		prefix := descriptor[i]
		if prefix == longItem {
			if i+1 >= len(descriptor) {
				return 0, false
			}
			i += 3 + int(descriptor[i+1])
			continue
		}
		length := int(prefix & 3)
		if length == 3 {
			length = 4
		}
		if i+1+length > len(descriptor) {
			return 0, false // truncated
		}
		var value uint32
		for n := 0; n < length; n++ {
			value |= uint32(descriptor[i+1+n]) << (8 * n)
		}
		i += 1 + length

		switch prefix & 0xfc {
		case itemUsagePage:
			page = value
		case itemReportSize:
			size = value
		case itemReportCount:
			count = value
		case itemReportID:
			report = uint8(value)
		case itemUsage:
			usages = append(usages, value)
		case itemUsageMin:
			min = value
		case itemUsageMax:
			max = value
		case itemOutput:
			if bits[report] == 0 && value&mainConstant == 0 && page == pageLED &&
				size == 1 && count == ledKanaID && isNumLockToKana(usages, min, max) {
				found[report] = true
				order = append(order, report)
			}
			bits[report] += size * count
			usages, min, max = nil, 0, 0
		case itemInput, itemFeature, itemCollection:
			usages, min, max = nil, 0, 0
		}
	}
	for _, r := range order {
		if found[r] && bits[r] <= ledReportBits {
			return r, true
		}
	}
	return 0, false
}

func isNumLockToKana(usages []uint32, min, max uint32) bool {
	if len(usages) == 0 {
		return min == ledNumLockID && max == ledKanaID
	}
	if len(usages) != ledKanaID {
		return false
	}
	for i, u := range usages {
		if u != uint32(ledNumLockID+i) {
			return false
		}
	}
	return true
}
