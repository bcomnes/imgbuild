package assetbuilder

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bcomnes/imgbuild/pkg/vmassets"
	"github.com/klauspost/compress/zstd"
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
		"C:Q1muslcheck==",
		"P:musl",
		"V:1.2.5-r8",
		"A:aarch64",
		"p:so:libc.musl-aarch64.so.1=1",
		"",
		"C:Q1partedcheck==",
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
	if pkgs[0].Checksum != "Q1partedcheck==" || pkgs[1].Checksum != "Q1muslcheck==" {
		t.Fatalf("checksums not parsed: %+v", pkgs)
	}
}

func TestExtractAPKMultistream(t *testing.T) {
	var apk bytes.Buffer
	apk.Write(makeTarGZStream(t, map[string]testTarEntry{
		".PKGINFO": {data: []byte("pkgname = demo\n"), mode: 0o644},
	}))
	apk.Write(makeTarGZStream(t, map[string]testTarEntry{
		"usr/bin/demo": {data: []byte("elf-bytes"), mode: 0o755},
	}))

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

func TestDefaultAlpineKeysParse(t *testing.T) {
	keys, err := DefaultAlpineKeys()
	if err != nil {
		t.Fatalf("DefaultAlpineKeys failed: %v", err)
	}
	for _, want := range []string{
		"alpine-devel@lists.alpinelinux.org-616ae350.rsa.pub",
		"alpine-devel@lists.alpinelinux.org-6165ee59.rsa.pub",
	} {
		if keys[want] == nil {
			t.Fatalf("missing bundled Alpine key %q", want)
		}
	}
}

func TestVerifyAPKIndexSignature(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const keyName = "test-alpine.rsa.pub"
	keys := map[string]*rsa.PublicKey{keyName: &priv.PublicKey}

	indexStream := makeTarGZStream(t, map[string]testTarEntry{
		"APKINDEX": {data: []byte("P:musl\nV:1.2.5-r0\n\n"), mode: 0o644},
	})

	// Valid RSA (SHA-1) signature.
	signedSHA1 := signAPKIndex(t, priv, keyName, crypto.SHA1, indexStream)
	if err := VerifyAPKIndexSignature(signedSHA1, keys); err != nil {
		t.Fatalf("VerifyAPKIndexSignature(SHA1) failed: %v", err)
	}

	// Valid RSA256 (SHA-256) signature.
	signedSHA256 := signAPKIndex(t, priv, keyName, crypto.SHA256, indexStream)
	if err := VerifyAPKIndexSignature(signedSHA256, keys); err != nil {
		t.Fatalf("VerifyAPKIndexSignature(SHA256) failed: %v", err)
	}

	// Tampered index stream must fail.
	tampered := append([]byte(nil), signedSHA256...)
	tampered[len(tampered)-10] ^= 0xff
	if err := VerifyAPKIndexSignature(tampered, keys); err == nil {
		t.Fatalf("expected tampered APKINDEX to fail verification")
	}

	// Untrusted key must fail.
	if err := VerifyAPKIndexSignature(signedSHA256, map[string]*rsa.PublicKey{"other.rsa.pub": &priv.PublicKey}); err == nil {
		t.Fatalf("expected untrusted key to fail verification")
	}

	// Unsigned single-stream index must fail.
	if err := VerifyAPKIndexSignature(indexStream, keys); err == nil {
		t.Fatalf("expected unsigned APKINDEX to fail verification")
	}

	// Trailing unsigned third stream must fail.
	var trailing bytes.Buffer
	trailing.Write(signedSHA256)
	trailing.Write(indexStream)
	if err := VerifyAPKIndexSignature(trailing.Bytes(), keys); err == nil {
		t.Fatalf("expected APKINDEX with extra trailing stream to fail verification")
	}

	// Forged APKINDEX smuggled into unsigned stream 0 alongside genuine signature must fail.
	sum := sha256.Sum256(indexStream)
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	smuggledSigStream := makeTarGZStream(t, map[string]testTarEntry{
		".SIGN.RSA256." + keyName: {data: sig, mode: 0o644},
		"APKINDEX":                {data: []byte("P:evil\nV:9.9-r0\n\n"), mode: 0o644},
	})
	var smuggled bytes.Buffer
	smuggled.Write(smuggledSigStream)
	smuggled.Write(indexStream)
	if err := VerifyAPKIndexSignature(smuggled.Bytes(), keys); err == nil {
		t.Fatalf("expected APKINDEX with smuggled entry in stream 0 to fail verification")
	}
}

func TestVerifyAPKChecksum(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const keyName = "test.rsa.pub"

	apkBytes, q1, q2 := makeSignedTestAPK(t, priv, keyName, map[string]testTarEntry{
		"usr/bin/hello": {data: []byte("hello-world"), mode: 0o755},
	})

	if err := VerifyAPKChecksum(apkBytes, q1); err != nil {
		t.Fatalf("VerifyAPKChecksum(Q1) failed: %v", err)
	}
	if err := VerifyAPKChecksum(apkBytes, q2); err != nil {
		t.Fatalf("VerifyAPKChecksum(Q2) failed: %v", err)
	}
	if err := VerifyAPKChecksum(apkBytes, ""); err == nil {
		t.Fatalf("expected empty expectedChecksum to fail")
	}
	if err := VerifyAPKChecksum(apkBytes, "Q1AAAAAAAAAAAAAAAAAAAAAAAAAAA="); err == nil {
		t.Fatalf("expected mismatched control checksum to fail")
	}

	// Corrupt the data stream while keeping control stream intact.
	streams, err := splitGzipStreams(apkBytes)
	if err != nil {
		t.Fatal(err)
	}
	badData := makeTarGZStream(t, map[string]testTarEntry{
		"usr/bin/hello": {data: []byte("tampered"), mode: 0o755},
	})
	var badAPK bytes.Buffer
	badAPK.Write(streams[0].raw)
	badAPK.Write(streams[1].raw)
	badAPK.Write(badData)
	if err := VerifyAPKChecksum(badAPK.Bytes(), q1); err == nil {
		t.Fatalf("expected tampered data stream to fail datahash verification")
	}

	// Trailing unverified 4th gzip stream must fail both VerifyAPKChecksum and ExtractAPK.
	var trailing bytes.Buffer
	trailing.Write(apkBytes)
	trailing.Write(badData)
	if err := VerifyAPKChecksum(trailing.Bytes(), q1); err == nil {
		t.Fatalf("expected apk with extra trailing stream to fail VerifyAPKChecksum")
	}
	if err := ExtractAPK(trailing.Bytes(), func(*tar.Header, []byte) error { return nil }); err == nil {
		t.Fatalf("expected apk with extra trailing stream to fail ExtractAPK")
	}

	// Smuggled payload file inside stream 0 (signature stream) must fail VerifyAPKChecksum and ExtractAPK.
	smuggledSig := makeTarGZStream(t, map[string]testTarEntry{
		".SIGN.RSA256." + keyName: {data: []byte("sig"), mode: 0o644},
		"usr/bin/evil":            {data: []byte("evil"), mode: 0o755},
	})
	var smuggledAPK bytes.Buffer
	smuggledAPK.Write(smuggledSig)
	smuggledAPK.Write(streams[1].raw)
	smuggledAPK.Write(streams[2].raw)
	if err := VerifyAPKChecksum(smuggledAPK.Bytes(), q1); err == nil {
		t.Fatalf("expected apk with smuggled file in stream 0 to fail VerifyAPKChecksum")
	}
	if err := ExtractAPK(smuggledAPK.Bytes(), func(*tar.Header, []byte) error { return nil }); err == nil {
		t.Fatalf("expected apk with smuggled file in stream 0 to fail ExtractAPK")
	}

	// Data stream present without datahash in .PKGINFO must fail.
	noHashCtrl := makeTarGZStream(t, map[string]testTarEntry{
		".PKGINFO": {data: []byte("pkgname = test\n"), mode: 0o644},
	})
	noHashSum := sha1.Sum(noHashCtrl)
	noHashQ1 := "Q1" + base64.StdEncoding.EncodeToString(noHashSum[:])
	var noHashAPK bytes.Buffer
	noHashAPK.Write(noHashCtrl)
	noHashAPK.Write(streams[2].raw)
	if err := VerifyAPKChecksum(noHashAPK.Bytes(), noHashQ1); err == nil {
		t.Fatalf("expected apk with data stream but missing datahash to fail")
	}
}

func TestFetchAPKIndexTTLRevalidationAndOfflineFallback(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const keyName = "test.rsa.pub"
	keys := map[string]*rsa.PublicKey{keyName: &priv.PublicKey}

	idxV1 := signAPKIndex(t, priv, keyName, crypto.SHA256, makeTarGZStream(t, map[string]testTarEntry{
		"APKINDEX": {data: []byte("P:demo\nV:1.0-r0\n\n"), mode: 0o644},
	}))
	idxV2 := signAPKIndex(t, priv, keyName, crypto.SHA256, makeTarGZStream(t, map[string]testTarEntry{
		"APKINDEX": {data: []byte("P:demo\nV:1.0-r1\n\n"), mode: 0o644},
	}))

	var (
		hits        atomic.Int32
		serveV2     atomic.Bool
		sawIfNone   atomic.Bool
		returnError atomic.Bool
	)

	client := newMockHTTPClient(func(r *http.Request) *http.Response {
		hits.Add(1)
		rec := httptest.NewRecorder()
		if returnError.Load() {
			rec.WriteHeader(http.StatusInternalServerError)
			return rec.Result()
		}
		if r.Header.Get("If-None-Match") == `"v1"` {
			sawIfNone.Store(true)
			if !serveV2.Load() {
				rec.WriteHeader(http.StatusNotModified)
				return rec.Result()
			}
		}
		if serveV2.Load() {
			rec.Header().Set("ETag", `"v2"`)
			_, _ = rec.Write(idxV2)
			return rec.Result()
		}
		rec.Header().Set("ETag", `"v1"`)
		_, _ = rec.Write(idxV1)
		return rec.Result()
	})

	cacheDir := t.TempDir()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	opts := FetchAPKIndexOptions{
		HTTPClient: client,
		CacheDir:   cacheDir,
		Keys:       keys,
		TTL:        24 * time.Hour,
		Now:        func() time.Time { return now },
	}

	// 1. Initial fetch populates cache.
	idx, err := FetchAPKIndexWithOptions(context.Background(), "https://mirror.test", "v3.25", "x86_64", []string{"main"}, opts)
	if err != nil {
		t.Fatalf("initial fetch failed: %v", err)
	}
	if idx.ByName["demo"].Version != "1.0-r0" {
		t.Fatalf("version = %q, want 1.0-r0", idx.ByName["demo"].Version)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}

	// 2. Within TTL: served from cache with no HTTP request.
	now = now.Add(12 * time.Hour)
	idx, err = FetchAPKIndexWithOptions(context.Background(), "https://mirror.test", "v3.25", "x86_64", []string{"main"}, opts)
	if err != nil {
		t.Fatalf("cached fetch failed: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected no network call within TTL; hits = %d", hits.Load())
	}

	// 3. After TTL: conditional revalidation gets 304 Not Modified and resets TTL.
	now = now.Add(24 * time.Hour)
	idx, err = FetchAPKIndexWithOptions(context.Background(), "https://mirror.test", "v3.25", "x86_64", []string{"main"}, opts)
	if err != nil {
		t.Fatalf("304 revalidation failed: %v", err)
	}
	if !sawIfNone.Load() {
		t.Fatalf("expected If-None-Match header during conditional revalidation")
	}
	if hits.Load() != 2 || idx.ByName["demo"].Version != "1.0-r0" {
		t.Fatalf("unexpected 304 result: hits=%d version=%q", hits.Load(), idx.ByName["demo"].Version)
	}

	// 4. After TTL with upstream update: 200 OK replaces cached index.
	serveV2.Store(true)
	now = now.Add(25 * time.Hour)
	idx, err = FetchAPKIndexWithOptions(context.Background(), "https://mirror.test", "v3.25", "x86_64", []string{"main"}, opts)
	if err != nil {
		t.Fatalf("200 revalidation failed: %v", err)
	}
	if idx.ByName["demo"].Version != "1.0-r1" {
		t.Fatalf("version = %q, want 1.0-r1", idx.ByName["demo"].Version)
	}

	// 5. After TTL while offline / server error: falls back to previously verified cached index.
	returnError.Store(true)
	now = now.Add(25 * time.Hour)
	idx, err = FetchAPKIndexWithOptions(context.Background(), "https://mirror.test", "v3.25", "x86_64", []string{"main"}, opts)
	if err != nil {
		t.Fatalf("expected offline fallback to verified cache, got error: %v", err)
	}
	if idx.ByName["demo"].Version != "1.0-r1" {
		t.Fatalf("offline fallback version = %q, want 1.0-r1", idx.ByName["demo"].Version)
	}

	// 6. ForceRevalidate bypasses fresh TTL and sends conditional revalidation.
	returnError.Store(false)
	hitsBefore := hits.Load()
	forceOpts := opts
	forceOpts.ForceRevalidate = true
	if _, err := FetchAPKIndexWithOptions(context.Background(), "https://mirror.test", "v3.25", "x86_64", []string{"main"}, forceOpts); err != nil {
		t.Fatalf("ForceRevalidate failed: %v", err)
	}
	if hits.Load() != hitsBefore+1 {
		t.Fatalf("expected ForceRevalidate to send HTTP request; hits = %d, want %d", hits.Load(), hitsBefore+1)
	}

	// 7. Context cancellation during revalidation must propagate context.Canceled instead of falling back to cache.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelOpts := opts
	cancelOpts.ForceRevalidate = true
	cancelOpts.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, r.Context().Err()
		}),
	}
	if _, err := FetchAPKIndexWithOptions(canceledCtx, "https://mirror.test", "v3.25", "x86_64", []string{"main"}, cancelOpts); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled revalidation error = %v, want context.Canceled", err)
	}
}

func TestBuildQemuSystemBundle(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const keyName = "test.rsa.pub"
	keys := map[string]*rsa.PublicKey{keyName: &priv.PublicKey}

	muslAPK, muslQ1, _ := makeSignedTestAPK(t, priv, keyName, map[string]testTarEntry{
		"lib/libc.musl-x86_64.so.1": {data: []byte("musl-libc"), mode: 0o755},
		"lib/ld-musl-x86_64.so.1":   {symlink: "/lib/libc.musl-x86_64.so.1"},
		"usr/share/doc/musl/README": {data: []byte("docs"), mode: 0o644},
	})
	qemuAPK, qemuQ1, _ := makeSignedTestAPK(t, priv, keyName, map[string]testTarEntry{
		"usr/bin/qemu-system-x86_64":       {data: []byte("qemu-bin"), mode: 0o755},
		"usr/bin/qemu-unrelated":           {data: []byte("skip-me"), mode: 0o755},
		"usr/lib/libslirp.so.0":            {data: []byte("slirp"), mode: 0o755},
		"usr/lib/libslirp-alias.so.0":      {hardlink: "usr/lib/libslirp.so.0"},
		"usr/lib/libstatic.a":              {data: []byte("static-lib"), mode: 0o644},
		"usr/share/qemu/bios-256k.bin":     {data: []byte("bios"), mode: 0o644},
		"usr/share/qemu/linuxboot_dma.bin": {data: []byte("dma"), mode: 0o644},
		"usr/share/qemu/keymaps/en-us":     {data: []byte("keymap"), mode: 0o644},
		"usr/share/qemu/edk2-x86_64.fd":    {data: []byte("edk2"), mode: 0o644},
	})

	mainIndex := signAPKIndex(t, priv, keyName, crypto.SHA256, makeTarGZStream(t, map[string]testTarEntry{
		"APKINDEX": {data: fmt.Appendf(nil, "C:%s\nP:musl\nV:1.2.6-r0\nA:x86_64\np:so:libc.musl-x86_64.so.1=1\n\n", muslQ1), mode: 0o644},
	}))
	commIndex := signAPKIndex(t, priv, keyName, crypto.SHA256, makeTarGZStream(t, map[string]testTarEntry{
		"APKINDEX": {data: fmt.Appendf(nil, "C:%s\nP:qemu-system-x86_64\nV:11.1.4-r0\nA:x86_64\nD:so:libc.musl-x86_64.so.1\n\n", qemuQ1), mode: 0o644},
	}))

	files := map[string][]byte{
		"/v3.25/main/x86_64/APKINDEX.tar.gz":                       mainIndex,
		"/v3.25/community/x86_64/APKINDEX.tar.gz":                  commIndex,
		"/v3.25/main/x86_64/musl-1.2.6-r0.apk":                     muslAPK,
		"/v3.25/community/x86_64/qemu-system-x86_64-11.1.4-r0.apk": qemuAPK,
	}

	client := newMockHTTPClient(func(r *http.Request) *http.Response {
		rec := httptest.NewRecorder()
		b, ok := files[r.URL.Path]
		if !ok {
			rec.WriteHeader(http.StatusNotFound)
			return rec.Result()
		}
		_, _ = rec.Write(b)
		return rec.Result()
	})

	outDir := t.TempDir()
	err = BuildQemuSystemBundle(context.Background(), BuildOptions{
		Arch:         "amd64",
		OutputDir:    outDir,
		CacheDir:     t.TempDir(),
		AlpineMirror: "https://mirror.test",
		APKIndexKeys: keys,
		HTTPClient:   client,
	})
	if err != nil {
		t.Fatalf("BuildQemuSystemBundle failed: %v", err)
	}

	bundlePath := filepath.Join(outDir, "qemu-system.tar.zst")
	raw, err := os.ReadFile(bundlePath)
	if err != nil {
		t.Fatalf("read bundle: %v", err)
	}
	zr, err := zstd.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("open zstd: %v", err)
	}
	defer zr.Close()

	got := make(map[string]tar.Header)
	tr := tar.NewReader(zr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read tar: %v", err)
		}
		got[hdr.Name] = *hdr
	}

	for _, want := range []string{
		"usr/bin/qemu-system-x86_64",
		"lib/libc.musl-x86_64.so.1",
		"lib/ld-musl-x86_64.so.1",
		"usr/lib/libslirp.so.0",
		"usr/lib/libslirp-alias.so.0",
		"usr/share/qemu/bios-256k.bin",
		"usr/share/qemu/linuxboot_dma.bin",
	} {
		if _, ok := got[want]; !ok {
			t.Errorf("bundle missing expected entry %q", want)
		}
	}
	if got["lib/ld-musl-x86_64.so.1"].Linkname != "libc.musl-x86_64.so.1" {
		t.Errorf("normalized symlink target = %q, want libc.musl-x86_64.so.1", got["lib/ld-musl-x86_64.so.1"].Linkname)
	}
	for _, unwanted := range []string{
		"usr/bin/qemu-unrelated",
		"usr/lib/libstatic.a",
		"usr/share/doc/musl/README",
		"usr/share/qemu/keymaps/en-us",
		"usr/share/qemu/edk2-x86_64.fd",
	} {
		if _, ok := got[unwanted]; ok {
			t.Errorf("bundle unexpectedly included %q", unwanted)
		}
	}

	// Verify the normalized bundle round-trips cleanly through vmassets.MaterializeQemuSystem.
	mat, err := vmassets.MaterializeQemuSystem(t.TempDir(), "amd64", raw)
	if err != nil {
		t.Fatalf("MaterializeQemuSystem round-trip failed: %v", err)
	}
	aliasBytes, err := os.ReadFile(filepath.Join(mat.RootDir, "usr", "lib", "libslirp-alias.so.0"))
	if err != nil || string(aliasBytes) != "slirp" {
		t.Fatalf("hardlink materialized content = (%q, %v), want slirp", aliasBytes, err)
	}
}

func TestSyncAlpineKeys(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const keyName = "test.rsa.pub"
	keys := map[string]*rsa.PublicKey{keyName: &priv.PublicKey}

	pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	pubPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})

	keysAPK, keysQ1, _ := makeSignedTestAPK(t, priv, keyName, map[string]testTarEntry{
		"usr/share/apk/keys/alpine-devel@lists.alpinelinux.org-newx64.rsa.pub":         {data: pubPEM, mode: 0o644},
		"usr/share/apk/keys/alpine-devel@lists.alpinelinux.org-newarm.rsa.pub":         {data: pubPEM, mode: 0o644},
		"usr/share/apk/keys/alpine-devel@lists.alpinelinux.org-skip.rsa.pub":           {data: pubPEM, mode: 0o644},
		"usr/share/apk/keys/x86_64/alpine-devel@lists.alpinelinux.org-newx64.rsa.pub":  {symlink: "../alpine-devel@lists.alpinelinux.org-newx64.rsa.pub"},
		"usr/share/apk/keys/aarch64/alpine-devel@lists.alpinelinux.org-newarm.rsa.pub": {symlink: "../alpine-devel@lists.alpinelinux.org-newarm.rsa.pub"},
		"usr/share/apk/keys/s390x/alpine-devel@lists.alpinelinux.org-skip.rsa.pub":     {symlink: "../alpine-devel@lists.alpinelinux.org-skip.rsa.pub"},
	})
	mainIndex := signAPKIndex(t, priv, keyName, crypto.SHA256, makeTarGZStream(t, map[string]testTarEntry{
		"APKINDEX": {data: fmt.Appendf(nil, "C:%s\nP:alpine-keys\nV:2.7-r0\nA:noarch\n\n", keysQ1), mode: 0o644},
	}))

	files := map[string][]byte{
		"/v3.26/main/x86_64/APKINDEX.tar.gz":        mainIndex,
		"/v3.26/main/x86_64/alpine-keys-2.7-r0.apk": keysAPK,
	}
	client := newMockHTTPClient(func(r *http.Request) *http.Response {
		rec := httptest.NewRecorder()
		b, ok := files[r.URL.Path]
		if !ok {
			rec.WriteHeader(http.StatusNotFound)
			return rec.Result()
		}
		_, _ = rec.Write(b)
		return rec.Result()
	})

	dstDir := t.TempDir()
	// Seed a retired key to confirm SyncAlpineKeys removes it.
	staleKey := filepath.Join(dstDir, "alpine-devel@lists.alpinelinux.org-retired.rsa.pub")
	if err := os.WriteFile(staleKey, pubPEM, 0o644); err != nil {
		t.Fatal(err)
	}

	opts := BuildOptions{
		AlpineMirror:  "https://mirror.test",
		AlpineVersion: "v3.26",
		CacheDir:      t.TempDir(),
		APKIndexKeys:  keys,
		HTTPClient:    client,
	}

	// CheckAlpineKeys must detect pending updates without modifying disk.
	pending, err := CheckAlpineKeys(context.Background(), opts, dstDir)
	if err != nil {
		t.Fatalf("CheckAlpineKeys failed: %v", err)
	}
	if !pending {
		t.Fatal("expected CheckAlpineKeys=true before sync")
	}
	if _, err := os.Stat(staleKey); err != nil {
		t.Fatalf("CheckAlpineKeys must not remove files on disk: %v", err)
	}

	changed, err := SyncAlpineKeys(context.Background(), opts, dstDir)
	if err != nil {
		t.Fatalf("SyncAlpineKeys failed: %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true on initial sync")
	}

	for _, want := range []string{
		"alpine-devel@lists.alpinelinux.org-newx64.rsa.pub",
		"alpine-devel@lists.alpinelinux.org-newarm.rsa.pub",
	} {
		raw, err := os.ReadFile(filepath.Join(dstDir, want))
		if err != nil {
			t.Fatalf("missing synced key %s: %v", want, err)
		}
		if _, err := parseRSAPublicKeyPEM(raw); err != nil {
			t.Fatalf("synced key %s invalid PEM: %v", want, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dstDir, "alpine-devel@lists.alpinelinux.org-skip.rsa.pub")); !os.IsNotExist(err) {
		t.Fatalf("unexpectedly synced s390x key")
	}
	if _, err := os.Stat(staleKey); !os.IsNotExist(err) {
		t.Fatalf("expected retired key to be removed")
	}

	provRaw, err := os.ReadFile(filepath.Join(dstDir, "provenance.json"))
	if err != nil {
		t.Fatalf("missing provenance.json: %v", err)
	}
	var prov AlpineKeysProvenance
	if err := json.Unmarshal(provRaw, &prov); err != nil {
		t.Fatalf("parse provenance.json: %v", err)
	}
	if prov.AlpineVersion != "v3.26" || prov.Package != "alpine-keys-2.7-r0.apk" || prov.UpdatedAt == "" || len(prov.Keys) != 2 {
		t.Fatalf("unexpected provenance: %+v", prov)
	}

	// Second call with same upstream keys must be a no-op and preserve provenance.json.
	pending, err = CheckAlpineKeys(context.Background(), opts, dstDir)
	if err != nil || pending {
		t.Fatalf("CheckAlpineKeys after sync = (%v, %v), want (false, nil)", pending, err)
	}
	changed, err = SyncAlpineKeys(context.Background(), opts, dstDir)
	if err != nil {
		t.Fatalf("second SyncAlpineKeys failed: %v", err)
	}
	if changed {
		t.Fatal("expected changed=false when keys and provenance are unchanged")
	}
	provRawAfter, err := os.ReadFile(filepath.Join(dstDir, "provenance.json"))
	if err != nil || !bytes.Equal(provRaw, provRawAfter) {
		t.Fatalf("provenance.json unexpectedly changed on no-op sync")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newMockHTTPClient(fn func(*http.Request) *http.Response) *http.Client {
	return &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return fn(r), nil
		}),
	}
}

type testTarEntry struct {
	data     []byte
	mode     int64
	symlink  string
	hardlink string
}

func makeTarGZStream(t *testing.T, entries map[string]testTarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for name, e := range entries {
		var hdr tar.Header
		switch {
		case e.symlink != "":
			hdr = tar.Header{
				Name:     name,
				Typeflag: tar.TypeSymlink,
				Mode:     0o777,
				Linkname: e.symlink,
			}
		case e.hardlink != "":
			hdr = tar.Header{
				Name:     name,
				Typeflag: tar.TypeLink,
				Mode:     0o644,
				Linkname: e.hardlink,
			}
		default:
			mode := e.mode
			if mode == 0 {
				mode = 0o644
			}
			hdr = tar.Header{
				Name:     name,
				Typeflag: tar.TypeReg,
				Mode:     mode,
				Size:     int64(len(e.data)),
			}
		}
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatal(err)
		}
		if e.symlink == "" && e.hardlink == "" && len(e.data) > 0 {
			if _, err := tw.Write(e.data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func signAPKIndex(t *testing.T, priv *rsa.PrivateKey, keyName string, hashAlgo crypto.Hash, indexStream []byte) []byte {
	t.Helper()
	var (
		digest  []byte
		sigName string
	)
	switch hashAlgo {
	case crypto.SHA1:
		sum := sha1.Sum(indexStream)
		digest = sum[:]
		sigName = ".SIGN.RSA." + keyName
	case crypto.SHA256:
		sum := sha256.Sum256(indexStream)
		digest = sum[:]
		sigName = ".SIGN.RSA256." + keyName
	default:
		t.Fatalf("unsupported hash %v", hashAlgo)
	}
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, hashAlgo, digest)
	if err != nil {
		t.Fatal(err)
	}
	sigStream := makeTarGZStream(t, map[string]testTarEntry{
		sigName: {data: sig, mode: 0o644},
	})
	var out bytes.Buffer
	out.Write(sigStream)
	out.Write(indexStream)
	return out.Bytes()
}

func makeSignedTestAPK(t *testing.T, priv *rsa.PrivateKey, keyName string, dataEntries map[string]testTarEntry) (apk []byte, q1, q2 string) {
	t.Helper()
	dataStream := makeTarGZStream(t, dataEntries)
	dataSum := sha256.Sum256(dataStream)
	pkgInfo := fmt.Sprintf("pkgname = test\ndatahash = %s\n", hex.EncodeToString(dataSum[:]))
	controlStream := makeTarGZStream(t, map[string]testTarEntry{
		".PKGINFO": {data: []byte(pkgInfo), mode: 0o644},
	})
	s1 := sha1.Sum(controlStream)
	s2 := sha256.Sum256(controlStream)
	q1 = "Q1" + base64.StdEncoding.EncodeToString(s1[:])
	q2 = "Q2" + base64.StdEncoding.EncodeToString(s2[:])

	var out bytes.Buffer
	if priv != nil {
		sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, s2[:])
		if err != nil {
			t.Fatal(err)
		}
		out.Write(makeTarGZStream(t, map[string]testTarEntry{
			".SIGN.RSA256." + keyName: {data: sig, mode: 0o644},
		}))
	}
	out.Write(controlStream)
	out.Write(dataStream)
	return out.Bytes(), q1, q2
}
