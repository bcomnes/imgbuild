package keysync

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
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/bcomnes/imgbuild/pkg/assetbuilder"
)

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

	keysAPK, keysQ1 := makeSignedTestAPK(t, priv, keyName, map[string]testTarEntry{
		"usr/share/apk/keys/alpine-devel@lists.alpinelinux.org-newx64.rsa.pub":         {data: pubPEM, mode: 0o644},
		"usr/share/apk/keys/alpine-devel@lists.alpinelinux.org-newarm.rsa.pub":         {data: pubPEM, mode: 0o644},
		"usr/share/apk/keys/alpine-devel@lists.alpinelinux.org-skip.rsa.pub":           {data: pubPEM, mode: 0o644},
		"usr/share/apk/keys/x86_64/alpine-devel@lists.alpinelinux.org-newx64.rsa.pub":  {symlink: "../alpine-devel@lists.alpinelinux.org-newx64.rsa.pub"},
		"usr/share/apk/keys/aarch64/alpine-devel@lists.alpinelinux.org-newarm.rsa.pub": {symlink: "../alpine-devel@lists.alpinelinux.org-newarm.rsa.pub"},
		"usr/share/apk/keys/s390x/alpine-devel@lists.alpinelinux.org-skip.rsa.pub":     {symlink: "../alpine-devel@lists.alpinelinux.org-skip.rsa.pub"},
	})
	mainIndex := signAPKIndex(t, priv, keyName, makeTarGZStream(t, map[string]testTarEntry{
		"APKINDEX": {data: fmt.Appendf(nil, "C:%s\nP:alpine-keys\nV:2.7-r0\nA:noarch\n\n", keysQ1), mode: 0o644},
	}))

	files := map[string][]byte{
		"/v3.26/main/x86_64/APKINDEX.tar.gz":        mainIndex,
		"/v3.26/main/x86_64/alpine-keys-2.7-r0.apk": keysAPK,
	}
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			b, ok := files[r.URL.Path]
			if !ok {
				rec.WriteHeader(http.StatusNotFound)
				return rec.Result(), nil
			}
			_, _ = rec.Write(b)
			return rec.Result(), nil
		}),
	}

	dstDir := t.TempDir()
	staleKey := filepath.Join(dstDir, "alpine-devel@lists.alpinelinux.org-retired.rsa.pub")
	if err := os.WriteFile(staleKey, pubPEM, 0o644); err != nil {
		t.Fatal(err)
	}

	opts := Options{
		AlpineRepo: assetbuilder.AlpineRepo{
			AlpineMirror:  "https://mirror.test",
			AlpineVersion: "v3.26",
			CacheDir:      t.TempDir(),
			APKIndexKeys:  keys,
			HTTPClient:    client,
		},
	}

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
		if _, err := assetbuilder.ParseRSAPublicKeyPEM(raw); err != nil {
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

type testTarEntry struct {
	data    []byte
	mode    int64
	symlink string
}

func makeTarGZStream(t *testing.T, entries map[string]testTarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for name, e := range entries {
		var hdr tar.Header
		if e.symlink != "" {
			hdr = tar.Header{Name: name, Typeflag: tar.TypeSymlink, Mode: 0o777, Linkname: e.symlink}
		} else {
			mode := e.mode
			if mode == 0 {
				mode = 0o644
			}
			hdr = tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: mode, Size: int64(len(e.data))}
		}
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatal(err)
		}
		if e.symlink == "" && len(e.data) > 0 {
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

func signAPKIndex(t *testing.T, priv *rsa.PrivateKey, keyName string, indexStream []byte) []byte {
	t.Helper()
	sum := sha256.Sum256(indexStream)
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	out.Write(makeTarGZStream(t, map[string]testTarEntry{
		".SIGN.RSA256." + keyName: {data: sig, mode: 0o644},
	}))
	out.Write(indexStream)
	return out.Bytes()
}

func makeSignedTestAPK(t *testing.T, priv *rsa.PrivateKey, keyName string, dataEntries map[string]testTarEntry) (apk []byte, q1 string) {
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
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, s2[:])
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	out.Write(makeTarGZStream(t, map[string]testTarEntry{
		".SIGN.RSA256." + keyName: {data: sig, mode: 0o644},
	}))
	out.Write(controlStream)
	out.Write(dataStream)
	return out.Bytes(), q1
}
