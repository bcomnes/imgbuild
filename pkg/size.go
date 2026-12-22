package imgbuild

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ParseSize parses a human-readable byte size such as "4G", "256M", "512MiB",
// "4GB", or plain byte counts like "4096".
//
// Single-letter suffixes (K, M, G, T) and IEC suffixes (KiB, MiB, GiB, TiB)
// use powers of 1024 to match Linux disk tools (sfdisk, qemu-img, truncate).
// SI suffixes (KB, MB, GB, TB) use powers of 1000.
func ParseSize(s string) (uint64, error) {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return 0, fmt.Errorf("empty size")
	}
	if strings.HasPrefix(raw, "-") {
		return 0, fmt.Errorf("invalid negative size %q", s)
	}

	// Split numeric prefix from unit suffix.
	idx := 0
	seenDot := false
	for idx < len(raw) {
		ch := raw[idx]
		if ch >= '0' && ch <= '9' {
			idx++
			continue
		}
		if ch == '.' && !seenDot {
			seenDot = true
			idx++
			continue
		}
		break
	}
	if idx == 0 {
		return 0, fmt.Errorf("invalid size %q", s)
	}

	numPart := raw[:idx]
	unitPart := strings.ToUpper(strings.TrimSpace(raw[idx:]))

	var mult float64
	switch unitPart {
	case "", "B":
		mult = 1
	case "K", "KI", "KIB":
		mult = 1024
	case "M", "MI", "MIB":
		mult = 1024 * 1024
	case "G", "GI", "GIB":
		mult = 1024 * 1024 * 1024
	case "T", "TI", "TIB":
		mult = 1024 * 1024 * 1024 * 1024
	case "KB":
		mult = 1000
	case "MB":
		mult = 1000 * 1000
	case "GB":
		mult = 1000 * 1000 * 1000
	case "TB":
		mult = 1000 * 1000 * 1000 * 1000
	default:
		return 0, fmt.Errorf("unknown size unit %q in %q", raw[idx:], s)
	}

	if !seenDot {
		n, err := strconv.ParseUint(numPart, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid size %q: %w", s, err)
		}
		umult := uint64(mult)
		if n > 0 && n > math.MaxUint64/umult {
			return 0, fmt.Errorf("size %q overflows uint64", s)
		}
		return n * umult, nil
	}

	f, err := strconv.ParseFloat(numPart, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	val := f * mult
	if val > float64(math.MaxUint64) {
		return 0, fmt.Errorf("size %q overflows uint64", s)
	}
	return uint64(math.Round(val)), nil
}
