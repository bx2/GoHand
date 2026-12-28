package anchors

import (
	"strconv"
	"strings"
)

const (
	alphabet           = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	capacity           = 26 * 36 * 36
	decimalCount       = 26 * 100
	remainingPerLetter = 36*36 - 100
)

// Keep A00..Z99 first. In the remaining blocks, a middle digit can
// precede only a letter (A0A..A9Z); a middle letter allows AA0..AZZ.
func label(id int) string {
	if id < 1 || id > capacity {
		return ""
	}
	n := id - 1
	if n < decimalCount {
		return string([]byte{'A' + byte(n/100), alphabet[n/10%10], alphabet[n%10]})
	}
	n -= decimalCount
	first := 'A' + byte(n/remainingPerLetter)
	suffix := n % remainingPerLetter
	if suffix < 10*26 {
		return string([]byte{first, alphabet[suffix/26], alphabet[10+suffix%26]})
	}
	suffix -= 10 * 26
	return string([]byte{first, alphabet[10+suffix/36], alphabet[suffix%36]})
}

// markerID accepts numeric history references and case-insensitive aliases.
// The marker grammar has already validated the three ASCII characters.
func markerID(base string) int {
	if len(base) != 3 || base[0] < 'A' {
		id, _ := strconv.Atoi(base)
		return id
	}
	base = strings.ToUpper(base)
	first := int(base[0] - 'A')
	mid, last := strings.IndexByte(alphabet, base[1]), strings.IndexByte(alphabet, base[2])
	if mid < 10 && last < 10 {
		return 1 + first*100 + mid*10 + last
	}
	offset := decimalCount + first*remainingPerLetter
	if mid < 10 {
		return 1 + offset + mid*26 + last - 10
	}
	return 1 + offset + 10*26 + (mid-10)*36 + last
}

// Display preserves the revision suffix. Beyond the fixed namespace,
// omit the gutter reference rather than recycling an earlier label.
func Display(ref string) string {
	base, version, _ := strings.Cut(strings.TrimPrefix(ref, "#"), "v")
	id, err := strconv.Atoi(base)
	if err != nil {
		return ""
	}
	s := label(id)
	if s != "" && version != "" {
		s += "v" + version
	}
	return s
}
