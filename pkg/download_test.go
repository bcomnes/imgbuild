package imgbuild

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bcomnes/imgbuild/pkg/progress"
	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newMockClient(fn roundTripFunc) *http.Client {
	return &http.Client{Transport: fn}
}

func mockResponse(status int, body []byte) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestFetchSourceHTTPCacheAndChecksumURL(t *testing.T) {
	payload := []byte("fake disk image contents for testing")
	digest := sha256Hex(payload)

	var hits atomic.Int32
	var gotUA string
	client := newMockClient(func(r *http.Request) (*http.Response, error) {
		gotUA = r.Header.Get("User-Agent")
		switch r.URL.Path {
		case "/test.img":
			hits.Add(1)
			resp := mockResponse(http.StatusOK, payload)
			resp.ContentLength = int64(len(payload))
			return resp, nil
		case "/test.img.sha256":
			body := "0000000000000000000000000000000000000000000000000000000000000000  other.img\n" + digest + "  test.img\n"
			return mockResponse(http.StatusOK, []byte(body)), nil
		default:
			return mockResponse(http.StatusNotFound, []byte("not found")), nil
		}
	})

	cacheDir := t.TempDir()
	src := SourceConfig{
		URLs:         []string{"https://example.invalid/missing.img", "https://example.invalid/test.img"},
		ChecksumURL:  "https://example.invalid/test.img.sha256",
		ChecksumType: "sha256",
		UserAgent:    "imgbuild-test/1.0",
	}

	var updates []progress.Update
	opts := DownloadOptions{
		CacheDir:         cacheDir,
		HTTPClient:       client,
		DownloadProgress: func(u progress.Update) { updates = append(updates, u) },
	}

	p1, err := FetchSource(context.Background(), src, "", opts)
	if err != nil {
		t.Fatalf("first FetchSource failed: %v", err)
	}
	if gotUA != "imgbuild-test/1.0" {
		t.Errorf("User-Agent = %q, want imgbuild-test/1.0", gotUA)
	}
	if hits.Load() != 1 {
		t.Fatalf("server hits = %d, want 1", hits.Load())
	}

	if len(updates) != 1 || updates[0].Label != "test.img" || !updates[0].Final || updates[0].Done != int64(len(payload)) || updates[0].Total != int64(len(payload)) || updates[0].Err != nil {
		t.Fatalf("unexpected transfer updates: %+v", updates)
	}
	updates = nil

	// Second call should hit the verified cache without re-downloading.
	p2, err := FetchSource(context.Background(), src, "", opts)
	if err != nil {
		t.Fatalf("second FetchSource failed: %v", err)
	}
	if p1 != p2 {
		t.Fatalf("cache path changed: %q vs %q", p1, p2)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected cache hit (1 server hit), got %d", hits.Load())
	}

	if len(updates) != 0 {
		t.Fatalf("cache hit reported transfer progress: %+v", updates)
	}

	// Corrupt cached file; FetchSource should discard it and re-download cleanly.
	if err := os.WriteFile(p1, []byte("corrupted"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := FetchSource(context.Background(), src, "", opts); err != nil {
		t.Fatalf("re-download after cache corruption failed: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected re-download (2 server hits), got %d", hits.Load())
	}
}

func TestFetchSourceChecksumMismatchFails(t *testing.T) {
	client := newMockClient(func(r *http.Request) (*http.Response, error) {
		return mockResponse(http.StatusOK, []byte("actual data")), nil
	})

	src := SourceConfig{
		URLs:     []string{"https://example.invalid/bad.img"},
		Checksum: "sha256:" + sha256Hex([]byte("different data")),
	}

	_, err := FetchSource(context.Background(), src, "", DownloadOptions{
		CacheDir:   t.TempDir(),
		HTTPClient: client,
	})
	if err == nil {
		t.Fatal("expected checksum mismatch error")
	}
	if !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestFetchSourceLocalFile(t *testing.T) {
	dir := t.TempDir()
	data := []byte("local-image-bytes")
	imgPath := filepath.Join(dir, "local.img")
	if err := os.WriteFile(imgPath, data, 0o644); err != nil {
		t.Fatal(err)
	}

	src := SourceConfig{
		URLs:     []string{"local.img"},
		Checksum: "sha256:" + sha256Hex(data),
	}

	got, err := FetchSource(context.Background(), src, dir, DownloadOptions{CacheDir: t.TempDir()})
	if err != nil {
		t.Fatalf("FetchSource local failed: %v", err)
	}
	if got != imgPath {
		t.Fatalf("got %q, want %q", got, imgPath)
	}
}

func TestExtractImageFormats(t *testing.T) {
	dir := t.TempDir()
	want := []byte("raw-disk-image-bytes-1234567890")

	t.Run("raw img", func(t *testing.T) {
		src := filepath.Join(dir, "in.img")
		dst := filepath.Join(dir, "out-raw.img")
		if err := os.WriteFile(src, want, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := ExtractImage(context.Background(), src, dst, nil, nil, nil); err != nil {
			t.Fatalf("ExtractImage raw failed: %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("extracted raw = %q, err = %v", got, err)
		}
	})

	t.Run("gzip", func(t *testing.T) {
		src := filepath.Join(dir, "in.img.gz")
		dst := filepath.Join(dir, "out-gz.img")
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		_, _ = gw.Write(want)
		_ = gw.Close()
		if err := os.WriteFile(src, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := ExtractImage(context.Background(), src, dst, nil, nil, nil); err != nil {
			t.Fatalf("ExtractImage gz failed: %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("extracted gz = %q, err = %v", got, err)
		}
	})

	t.Run("gzip with trailing metadata", func(t *testing.T) {
		src := filepath.Join(dir, "in-trailing.img.gz")
		dst := filepath.Join(dir, "out-trailing.img")
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		_, _ = gw.Write(want)
		_ = gw.Close()
		buf.Write([]byte("OPENWRT-METADATA-TRAILER\x00\x00"))
		if err := os.WriteFile(src, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := ExtractImage(context.Background(), src, dst, nil, nil, nil); err != nil {
			t.Fatalf("ExtractImage gz with trailing bytes failed: %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("extracted gz = %q, err = %v", got, err)
		}
	})

	t.Run("xz", func(t *testing.T) {
		src := filepath.Join(dir, "in.img.xz")
		dst := filepath.Join(dir, "out-xz.img")
		var buf bytes.Buffer
		xw, err := xz.NewWriter(&buf)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = xw.Write(want)
		if err := xw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(src, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := ExtractImage(context.Background(), src, dst, nil, nil, nil); err != nil {
			t.Fatalf("ExtractImage xz failed: %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("extracted xz = %q, err = %v", got, err)
		}
	})

	t.Run("zstd", func(t *testing.T) {
		src := filepath.Join(dir, "in.img.zst")
		dst := filepath.Join(dir, "out-zst.img")
		var buf bytes.Buffer
		zw, err := zstd.NewWriter(&buf)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = zw.Write(want)
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(src, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := ExtractImage(context.Background(), src, dst, nil, nil, nil); err != nil {
			t.Fatalf("ExtractImage zst failed: %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("extracted zst = %q, err = %v", got, err)
		}
	})

	t.Run("zip", func(t *testing.T) {
		src := filepath.Join(dir, "in.zip")
		dst := filepath.Join(dir, "out-zip.img")
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		fw, _ := zw.Create("README.txt")
		_, _ = fw.Write([]byte("ignored"))
		iw, _ := zw.Create("os.img")
		_, _ = iw.Write(want)
		_ = zw.Close()
		if err := os.WriteFile(src, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := ExtractImage(context.Background(), src, dst, nil, nil, nil); err != nil {
			t.Fatalf("ExtractImage zip failed: %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("extracted zip = %q, err = %v", got, err)
		}
	})
}

func TestParseChecksumFileBSDFormat(t *testing.T) {
	digest := sha256Hex([]byte("hello"))
	content := "SHA256 (foo.img.xz) = " + digest + "\n"
	spec, err := parseChecksumFile(content, "foo.img.xz", "")
	if err != nil {
		t.Fatalf("parseChecksumFile BSD failed: %v", err)
	}
	if spec.Algo != "sha256" || spec.Digest != digest {
		t.Fatalf("got %+v, want sha256:%s", spec, digest)
	}
}
