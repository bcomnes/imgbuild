package imgbuild

import (
	"math"
	"testing"
)

func TestParseSize(t *testing.T) {
	tests := []struct {
		input string
		want  uint64
	}{
		{"0", 0},
		{"512", 512},
		{"512B", 512},
		{"1K", 1024},
		{"1KiB", 1024},
		{"1KB", 1000},
		{"256M", 256 * 1024 * 1024},
		{"256MiB", 256 * 1024 * 1024},
		{"256MB", 256 * 1000 * 1000},
		{"4G", 4 * 1024 * 1024 * 1024},
		{"4GiB", 4 * 1024 * 1024 * 1024},
		{"4GB", 4 * 1000 * 1000 * 1000},
		{"1.5G", 1610612736},
		{" 2g ", 2 * 1024 * 1024 * 1024},
		{"1T", 1024 * 1024 * 1024 * 1024},
	}

	for _, tc := range tests {
		got, err := ParseSize(tc.input)
		if err != nil {
			t.Errorf("ParseSize(%q) unexpected error: %v", tc.input, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseSize(%q) = %d, want %d", tc.input, got, tc.want)
		}
	}
}

func TestParseSizeInvalid(t *testing.T) {
	invalids := []string{"", "   ", "-4G", "G", "4X", "1.2.3G", "99999999999999999999T"}
	for _, in := range invalids {
		if got, err := ParseSize(in); err == nil {
			t.Errorf("ParseSize(%q) = %d, expected error", in, got)
		}
	}
}

func TestFormatBytes(t *testing.T) {
	tests := []struct {
		input int64
		want  string
	}{
		{0, "0 B"},
		{1, "1 B"},
		{512, "512 B"},
		{1023, "1023 B"},
		{1024, "1.0 KiB"},
		{1536, "1.5 KiB"},
		{1024 * 1024, "1.0 MiB"},
		{1024 * 1024 * 1024, "1.0 GiB"},
		{3 * 1024 * 1024 * 1024 * 1024, "3.0 TiB"},
		{-1, "-1 B"},
		{-512, "-512 B"},
		{-1024, "-1.0 KiB"},
		{-1536, "-1.5 KiB"},
		{math.MinInt64, "-8.0 EiB"},
		{math.MaxInt64, "8.0 EiB"},
	}

	for _, tc := range tests {
		if got := FormatBytes(tc.input); got != tc.want {
			t.Errorf("FormatBytes(%d) = %q, want %q", tc.input, got, tc.want)
		}
	}
}
