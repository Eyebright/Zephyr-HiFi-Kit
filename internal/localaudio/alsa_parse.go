package localaudio

import (
	"regexp"
	"strconv"
	"strings"
)

// aplayLLine is one `aplay -l` row:
// card 0: PCH [HDA Intel PCH], device 0: ALC892 Analog [ALC892 Analog]
var aplayLLine = regexp.MustCompile(`^card\s+(\d+):\s+(.+?),\s+device\s+(\d+):\s+(.+)$`)

// parseAplayL turns `aplay -l` into devices keyed by hw:card,device. ALSA prints
// both a short id and a long name in brackets; the long name is what a person
// recognises, and the device description after it separates a card's analogue
// and HDMI outputs, which otherwise look identical.
func parseAplayL(out string) []Device {
	var list []Device
	for _, line := range strings.Split(out, "\n") {
		m := aplayLLine.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		_, err1 := strconv.Atoi(m[1])
		_, err2 := strconv.Atoi(m[3])
		if err1 != nil || err2 != nil {
			continue
		}
		name := bracketOrRaw(m[2])
		if description := bracketOrRaw(m[4]); description != "" && description != name {
			if name == "" {
				name = description
			} else {
				name += " · " + description
			}
		}
		if name == "" {
			name = "ALSA " + m[1] + "," + m[3]
		}
		list = append(list, Device{ID: "hw:" + m[1] + "," + m[3], Name: name})
	}
	return list
}

func bracketOrRaw(text string) string {
	text = strings.TrimSpace(text)
	if start := strings.IndexByte(text, '['); start >= 0 {
		if end := strings.LastIndexByte(text, ']'); end > start {
			return strings.TrimSpace(text[start+1 : end])
		}
	}
	return strings.TrimSuffix(text, ",")
}

// parseAplayLNames returns the ALSA device names from `aplay -L`, where a name
// starts at column 0 and its description is the indented line below it.
func parseAplayLNames(out string) []string {
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if line == "" || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		names = append(names, strings.TrimSpace(line))
	}
	return names
}
