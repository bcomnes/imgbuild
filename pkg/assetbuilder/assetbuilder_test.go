package assetbuilder

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"strings"
	"testing"
)

func TestCPIOBuilderFormat(t *testing.T) {
	b := NewCPIOBuilder()
	b.AddFile("init", 0o755, []byte("#!/bin/sh\n"))
	b.AddSymlink("bin/sh", "busybox.static")
	b.AddDir("proc", 0o755)

	var out bytes.Buffer
	n, err := b.WriteTo(&out)
	if err != nil {
		t.Fatalf("WriteTo failed: %v", err)
	}
	if int64(out.Len()) != n {
		t.Fatalf("returned byte count %d != buffer len %d", n, out.Len())
	}
	raw := out.Bytes()
	if !bytes.HasPrefix(raw, []byte("070701")) {
		t.Fatalf("missing newc magic prefix")
	}
	if !bytes.Contains(raw, []byte("TRAILER!!!\x00")) {
		t.Fatalf("missing TRAILER!!! sentinel")
	}
	if !bytes.Contains(raw, []byte("bin/sh\x00")) {
		t.Fatalf("missing bin/sh entry")
	}
	if !bytes.Contains(raw, []byte("busybox.static")) {
		t.Fatalf("missing symlink target")
	}
}

func TestParseAPKIndexAndResolveDependencies(t *testing.T) {
	indexText := strings.Join([]string{
		"P:musl",
		"V:1.2.5-r8",
		"A:aarch64",
		"p:so:libc.musl-aarch64.so.1=1",
		"",
		"P:parted",
		"V:3.6-r3",
		"A:aarch64",
		"D:so:libc.musl-aarch64.so.1>=1 !conflict-pkg",
		"",
	}, "\n")

	idx := &APKIndex{}
	ParseAPKIndex(indexText, "main", idx)

	pkgs, err := idx.ResolveDependencies([]string{"parted"})
	if err != nil {
		t.Fatalf("ResolveDependencies failed: %v", err)
	}
	if len(pkgs) != 2 {
		t.Fatalf("resolved %d packages, want 2: %+v", len(pkgs), pkgs)
	}
	if pkgs[0].Name != "parted" || pkgs[1].Name != "musl" {
		t.Fatalf("unexpected resolved order: %+v", pkgs)
	}
}

func TestExtractAPKMultistream(t *testing.T) {
	// Construct a 2-stream concatenated gzip tar archive (control stream + data stream),
	// matching Alpine's real .apk format.
	var apk bytes.Buffer

	writeTarGZ := func(files map[string][]byte) {
		gw := gzip.NewWriter(&apk)
		tw := tar.NewWriter(gw)
		for name, content := range files {
			_ = tw.WriteHeader(&tar.Header{
				Name:     name,
				Mode:     0o755,
				Size:     int64(len(content)),
				Typeflag: tar.TypeReg,
			})
			_, _ = tw.Write(content)
		}
		_ = tw.Close()
		_ = gw.Close()
	}

	writeTarGZ(map[string][]byte{".PKGINFO": []byte("pkgname = demo\n")})
	writeTarGZ(map[string][]byte{"usr/bin/demo": []byte("elf-bytes")})

	got := make(map[string][]byte)
	err := ExtractAPK(apk.Bytes(), func(hdr *tar.Header, data []byte) error {
		got[cleanCPIOName(hdr.Name)] = append([]byte(nil), data...)
		return nil
	})
	if err != nil {
		t.Fatalf("ExtractAPK failed: %v", err)
	}
	if _, hasMeta := got[".PKGINFO"]; hasMeta {
		t.Fatalf("expected .PKGINFO metadata to be skipped")
	}
	if string(got["usr/bin/demo"]) != "elf-bytes" {
		t.Fatalf("extracted usr/bin/demo = %q, want elf-bytes", got["usr/bin/demo"])
	}
}

func TestUnwrapARM64KernelZimg(t *testing.T) {
	wantImage := []byte("UNCOMPRESSED-ARM64-LINUX-KERNEL-IMAGE-DATA")

	var gzPayload bytes.Buffer
	gw := gzip.NewWriter(&gzPayload)
	_, _ = gw.Write(wantImage)
	_ = gw.Close()

	// Build a minimal Linux EFI zboot ("MZ\x00\x00zimg") container.
	const headerLen = 64
	zimg := make([]byte, headerLen+gzPayload.Len())
	copy(zimg[0:4], []byte{'M', 'Z', 0, 0})
	copy(zimg[4:8], []byte("zimg"))
	zimg[8] = headerLen
	sz := uint32(gzPayload.Len())
	zimg[12] = byte(sz)
	zimg[13] = byte(sz >> 8)
	zimg[14] = byte(sz >> 16)
	zimg[15] = byte(sz >> 24)
	copy(zimg[24:28], []byte("gzip"))
	copy(zimg[headerLen:], gzPayload.Bytes())

	got, err := unwrapARM64Kernel(zimg)
	if err != nil {
		t.Fatalf("unwrapARM64Kernel(zimg) failed: %v", err)
	}
	if !bytes.Equal(got, wantImage) {
		t.Fatalf("got %q, want %q", got, wantImage)
	}

	gotGZ, err := unwrapARM64Kernel(gzPayload.Bytes())
	if err != nil {
		t.Fatalf("unwrapARM64Kernel(gzip) failed: %v", err)
	}
	if !bytes.Equal(gotGZ, wantImage) {
		t.Fatalf("got %q, want %q", gotGZ, wantImage)
	}
}
