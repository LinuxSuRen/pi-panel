package board

import (
	"encoding/binary"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
)

// Info describes the detected Raspberry Pi board and its physical header.
type Info struct {
	Model        string      `json:"model"`
	Revision     string      `json:"revision,omitempty"`
	Processor    string      `json:"processor,omitempty"`
	Memory       string      `json:"memory,omitempty"`
	Manufacturer string      `json:"manufacturer,omitempty"`
	HeaderPins   int         `json:"header_pins"`
	Detected     bool        `json:"detected"`
	Pinout       []HeaderPin `json:"pinout"`
}

type oldRevision struct {
	model      string
	memory     string
	headerPins int
}

var oldRevisions = map[string]oldRevision{
	"0002": {"Model B Rev 1.0", "256 MB", 26},
	"0003": {"Model B Rev 1.0", "256 MB", 26},
	"0004": {"Model B Rev 2.0", "256 MB", 26},
	"0005": {"Model B Rev 2.0", "256 MB", 26},
	"0006": {"Model B Rev 2.0", "256 MB", 26},
	"0007": {"Model A Rev 2.0", "256 MB", 26},
	"0008": {"Model A Rev 2.0", "256 MB", 26},
	"0009": {"Model A Rev 2.0", "256 MB", 26},
	"000d": {"Model B Rev 2.0", "512 MB", 26},
	"000e": {"Model B Rev 2.0", "512 MB", 26},
	"000f": {"Model B Rev 2.0", "512 MB", 26},
	"0010": {"Model B+ Rev 1.0", "512 MB", 40},
	"0011": {"Compute Module 1", "512 MB", 40},
	"0012": {"Model A+ Rev 1.1", "256 MB", 40},
	"0013": {"Model B+ Rev 1.2", "512 MB", 40},
	"0014": {"Compute Module 1", "512 MB", 40},
	"0015": {"Model A+ Rev 1.1", "512 MB", 40},
}

var modelNames = map[int]string{
	0x00: "Model A",
	0x01: "Model B",
	0x02: "Model A+",
	0x03: "Model B+",
	0x04: "2 Model B",
	0x06: "Compute Module 1",
	0x08: "3 Model B",
	0x09: "Zero",
	0x0a: "Compute Module 3",
	0x0c: "Zero W",
	0x0d: "3 Model B+",
	0x0e: "3 Model A+",
	0x10: "Compute Module 3+",
	0x11: "4 Model B",
	0x12: "Zero 2 W",
	0x13: "400",
	0x14: "Compute Module 4",
	0x15: "CM4S",
	0x17: "5",
	0x18: "Compute Module 5",
	0x19: "500/500+",
	0x1a: "CM5 Lite",
	0x1b: "CM0",
}

var processorNames = map[uint64]string{
	0: "BCM2835",
	1: "BCM2836",
	2: "BCM2837",
	3: "BCM2711",
	4: "BCM2712",
}

var memoryNames = map[uint64]string{
	0: "256 MB",
	1: "512 MB",
	2: "1 GB",
	3: "2 GB",
	4: "4 GB",
	5: "8 GB",
	6: "16 GB",
	7: "其他容量",
}

var manufacturerNames = map[uint64]string{
	0: "Sony UK",
	1: "Egoman",
	2: "Embest",
	3: "Sony Japan",
	4: "Embest",
	5: "Stadium",
}

var (
	detectOnce sync.Once
	detected   Info
)

// Detect reads the board revision from the device tree or /proc/cpuinfo. It
// never fails: on non-Raspberry-Pi hosts it falls back to a 40-pin header and
// Detected=false so the UI can still show the standard pinout.
func Detect() Info {
	detectOnce.Do(func() {
		detected = detect()
	})
	return cloneInfo(detected)
}

func detect() Info {
	revision := readRevision()
	if info, ok := ParseRevision(revision); ok {
		if model := readModel(); model != "" {
			info.Model = model
		}
		return info
	}
	return Info{
		Model:      readModel(),
		HeaderPins: len(header40),
		Pinout:     Header(len(header40)),
	}
}

// ParseRevision decodes a Raspberry Pi revision code. It reports false when
// the value is not a known Raspberry Pi revision.
func ParseRevision(raw string) (Info, bool) {
	value := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "0x")))
	code, err := strconv.ParseUint(value, 16, 32)
	if err != nil {
		return Info{}, false
	}
	if len(value) < 4 {
		value = fmt.Sprintf("%08x", code)
	}

	info := Info{Revision: strings.ToUpper(value), Detected: true}
	if code&(1<<23) == 0 {
		old, ok := oldRevisions[value]
		if !ok {
			return Info{}, false
		}
		info.Model = "Raspberry Pi " + old.model
		info.Memory = old.memory
		info.HeaderPins = old.headerPins
		info.Pinout = Header(old.headerPins)
		applyRevisionOverrides(&info)
		return info, true
	}

	typeCode := int((code >> 4) & 0xff)
	name := modelNames[typeCode]
	if name == "" {
		name = fmt.Sprintf("未知型号 (0x%02X)", typeCode)
	}
	boardRev := int(code & 0x0f)
	if boardRev <= 9 {
		info.Model = fmt.Sprintf("Raspberry Pi %s Rev 1.%d", name, boardRev)
	} else {
		info.Model = fmt.Sprintf("Raspberry Pi %s Rev %d", name, boardRev)
	}
	info.Processor = processorNames[(code>>12)&0x0f]
	info.Memory = memoryNames[(code>>20)&0x07]
	info.Manufacturer = manufacturerNames[(code>>16)&0x0f]
	info.HeaderPins = headerPinsForType(typeCode)
	info.Pinout = Header(info.HeaderPins)
	applyRevisionOverrides(&info)
	return info, true
}

// applyRevisionOverrides handles the few early boards whose pinout differs
// from the later standard header. Revision 1 Model B used GPIO21 on pin 26.
func applyRevisionOverrides(info *Info) {
	if !strings.EqualFold(info.Revision, "0002") && !strings.EqualFold(info.Revision, "0003") {
		return
	}
	for i := range info.Pinout {
		if info.Pinout[i].Number != 26 {
			continue
		}
		info.Pinout[i].BCM = 21
		info.Pinout[i].Name = "GPIO21"
		info.Pinout[i].Function = ""
	}
}

func headerPinsForType(typeCode int) int {
	// The original A and B boards used the 26-pin header. Compute modules
	// expose GPIO through an IO board, which follows the 40-pin layout.
	if typeCode == 0x00 || typeCode == 0x01 {
		return 26
	}
	return len(header40)
}

func readRevision() string {
	if raw, err := os.ReadFile("/proc/device-tree/system/linux,revision"); err == nil {
		if text := strings.TrimRight(string(raw), "\x00\n "); text != "" {
			if _, err := strconv.ParseUint(strings.TrimPrefix(text, "0x"), 16, 32); err == nil {
				return text
			}
		}
		if len(raw) >= 4 {
			return fmt.Sprintf("%08x", binary.BigEndian.Uint32(raw[:4]))
		}
	}
	raw, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "Revision") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 3 {
			return fields[2]
		}
	}
	return ""
}

func readModel() string {
	raw, err := os.ReadFile("/proc/device-tree/model")
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(raw), "\x00\n ")
}

func cloneInfo(info Info) Info {
	info.Pinout = append([]HeaderPin(nil), info.Pinout...)
	return info
}
