package arch

import "testing"

func TestGoToAlpineAndQemuSystemBinary(t *testing.T) {
	for _, tc := range []struct {
		goArch     string
		wantAlpine string
		wantQemu   string
	}{
		{"amd64", "x86_64", "qemu-system-x86_64"},
		{"arm64", "aarch64", "qemu-system-aarch64"},
	} {
		gotAlpine, err := GoToAlpine(tc.goArch)
		if err != nil || gotAlpine != tc.wantAlpine {
			t.Errorf("GoToAlpine(%q) = (%q, %v), want (%q, nil)", tc.goArch, gotAlpine, err, tc.wantAlpine)
		}
		gotQemu, err := QemuSystemBinary(tc.goArch)
		if err != nil || gotQemu != tc.wantQemu {
			t.Errorf("QemuSystemBinary(%q) = (%q, %v), want (%q, nil)", tc.goArch, gotQemu, err, tc.wantQemu)
		}
	}
	if _, err := GoToAlpine("riscv64"); err == nil {
		t.Fatal("expected error for unsupported GoToAlpine arch")
	}
	if _, err := QemuSystemBinary("riscv64"); err == nil {
		t.Fatal("expected error for unsupported QemuSystemBinary arch")
	}
}
