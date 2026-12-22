package assetbuilder

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/bcomnes/imgbuild/pkg/fsutil"
)

// ParseRSAPublicKeyPEM parses a PEM-encoded PKIX RSA public key (such as an Alpine .rsa.pub file).
func ParseRSAPublicKeyPEM(pemBytes []byte) (*rsa.PublicKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("invalid PEM block")
	}
	pubAny, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	pub, ok := pubAny.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("expected RSA public key, got %T", pubAny)
	}
	return pub, nil
}

type gzipStream struct {
	raw          []byte
	decompressed []byte
}

// splitGzipStreams separates a concatenated multi-stream gzip archive (such as an
// Alpine APKINDEX.tar.gz or .apk) into each stream's raw compressed bytes and decompressed payload.
func splitGzipStreams(data []byte) ([]gzipStream, error) {
	if len(data) == 0 {
		return nil, errors.New("empty gzip input")
	}

	r := bytes.NewReader(data)
	br := bufio.NewReader(r)
	gz, err := gzip.NewReader(br)
	if err != nil {
		return nil, fmt.Errorf("open gzip stream: %w", err)
	}
	defer gz.Close()

	var streams []gzipStream
	start := 0
	for {
		gz.Multistream(false)
		decompressed, err := io.ReadAll(gz)
		if err != nil {
			return nil, fmt.Errorf("decompress gzip stream %d: %w", len(streams), err)
		}
		end := len(data) - r.Len() - br.Buffered()
		if end <= start || end > len(data) {
			return nil, fmt.Errorf("invalid gzip stream %d bounds (%d..%d of %d)", len(streams), start, end, len(data))
		}
		streams = append(streams, gzipStream{
			raw:          data[start:end],
			decompressed: decompressed,
		})
		start = end
		if start == len(data) {
			break
		}
		if err := gz.Reset(br); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("advance gzip stream %d: %w", len(streams), err)
		}
	}
	return streams, nil
}

// VerifyAPKIndexSignature verifies the Alpine RSA signature stream on APKINDEX.tar.gz
// against keys (defaulting to DefaultAlpineKeys when nil).
func VerifyAPKIndexSignature(indexGZ []byte, keys map[string]*rsa.PublicKey) error {
	_, err := verifyAndSplitAPKIndex(indexGZ, keys)
	return err
}

func verifyAndExtractAPKIndex(indexGZ []byte, keys map[string]*rsa.PublicKey) ([]byte, error) {
	indexTar, err := verifyAndSplitAPKIndex(indexGZ, keys)
	if err != nil {
		return nil, err
	}
	data, ok, err := readFileFromTar(indexTar, "APKINDEX")
	if err != nil {
		return nil, fmt.Errorf("read APKINDEX entry: %w", err)
	}
	if !ok {
		return nil, errors.New("APKINDEX entry not found in verified index stream")
	}
	return data, nil
}

func verifyAndSplitAPKIndex(indexGZ []byte, keys map[string]*rsa.PublicKey) ([]byte, error) {
	if len(keys) == 0 {
		var err error
		keys, err = DefaultAlpineKeys()
		if err != nil {
			return nil, err
		}
	}

	streams, err := splitGzipStreams(indexGZ)
	if err != nil {
		return nil, fmt.Errorf("split APKINDEX gzip streams: %w", err)
	}
	if len(streams) != 2 {
		return nil, fmt.Errorf("unexpected APKINDEX.tar.gz stream count (expected 2: signature + index, got %d)", len(streams))
	}

	sigName, sigBytes, err := readSignatureFromTar(streams[0].decompressed)
	if err != nil {
		return nil, fmt.Errorf("read APKINDEX signature: %w", err)
	}

	var (
		hashAlgo crypto.Hash
		keyName  string
		digest   []byte
	)
	switch {
	case strings.HasPrefix(sigName, ".SIGN.RSA256."):
		hashAlgo = crypto.SHA256
		keyName = strings.TrimPrefix(sigName, ".SIGN.RSA256.")
		sum := sha256.Sum256(streams[1].raw)
		digest = sum[:]
	case strings.HasPrefix(sigName, ".SIGN.RSA."):
		hashAlgo = crypto.SHA1
		keyName = strings.TrimPrefix(sigName, ".SIGN.RSA.")
		sum := sha1.Sum(streams[1].raw)
		digest = sum[:]
	default:
		return nil, fmt.Errorf("unsupported Alpine signature format %q", sigName)
	}

	pub, ok := keys[keyName]
	if !ok {
		return nil, fmt.Errorf("untrusted Alpine signing key %q", keyName)
	}
	if err := rsa.VerifyPKCS1v15(pub, hashAlgo, digest, sigBytes); err != nil {
		return nil, fmt.Errorf("invalid Alpine signature (%s): %w", keyName, err)
	}
	return streams[1].decompressed, nil
}

func readSignatureFromTar(tarBytes []byte) (name string, sig []byte, err error) {
	tr := tar.NewReader(bytes.NewReader(tarBytes))
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", nil, err
		}
		clean := fsutil.CleanArchivePath(hdr.Name)
		if hdr.Typeflag != tar.TypeReg || strings.Contains(clean, "/") || !strings.HasPrefix(clean, ".SIGN.") {
			return "", nil, fmt.Errorf("unexpected entry %q in signature stream", hdr.Name)
		}
		if name != "" {
			return "", nil, fmt.Errorf("multiple signature entries in signature stream (%q and %q)", name, clean)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return "", nil, err
		}
		name = clean
		sig = b
	}
	if name == "" {
		return "", nil, errors.New("no .SIGN.* entry found in signature stream")
	}
	return name, sig, nil
}

// VerifyAPKChecksum verifies an Alpine .apk package's structure, control stream against
// the signed APKINDEX C: checksum (Q1=SHA-1, Q2=SHA-256), and data stream against the
// SHA-256 datahash field inside .PKGINFO.
func VerifyAPKChecksum(apkBytes []byte, expectedChecksum string) error {
	if expectedChecksum == "" {
		return errors.New("expected apk checksum must not be empty")
	}

	streams, controlIdx, pkgInfoBytes, err := splitAndValidateAPKStreams(apkBytes)
	if err != nil {
		return err
	}

	if err := verifyControlChecksum(streams[controlIdx].raw, expectedChecksum); err != nil {
		return err
	}

	dataHash := parsePKGInfoDataHash(pkgInfoBytes)
	hasDataStream := controlIdx+1 < len(streams)
	switch {
	case !hasDataStream && dataHash != "":
		return errors.New("apk declares datahash but is missing data stream")
	case hasDataStream && dataHash == "":
		return errors.New("apk has data stream but .PKGINFO is missing datahash")
	case hasDataStream:
		sum := sha256.Sum256(streams[controlIdx+1].raw)
		got := hex.EncodeToString(sum[:])
		if !strings.EqualFold(got, dataHash) {
			return fmt.Errorf("apk data stream sha256 mismatch (got %s, want %s)", got, dataHash)
		}
	}
	return nil
}

// splitAndValidateAPKStreams splits an .apk into gzip streams and enforces the Alpine v2
// layout: [optional signature stream containing only .SIGN.*], [control stream with .PKGINFO],
// [optional data stream].
func splitAndValidateAPKStreams(apkBytes []byte) (streams []gzipStream, controlIdx int, pkgInfoBytes []byte, err error) {
	streams, err = splitGzipStreams(apkBytes)
	if err != nil {
		return nil, -1, nil, fmt.Errorf("split apk gzip streams: %w", err)
	}

	controlIdx = -1
	for i := 0; i < len(streams) && i <= 1; i++ {
		if b, ok, readErr := readFileFromTar(streams[i].decompressed, ".PKGINFO"); readErr != nil {
			return nil, -1, nil, fmt.Errorf("read apk stream %d: %w", i, readErr)
		} else if ok {
			controlIdx = i
			pkgInfoBytes = b
			break
		}
	}
	if controlIdx < 0 {
		return nil, -1, nil, errors.New("apk missing .PKGINFO control stream in stream 0 or 1")
	}
	if controlIdx == 1 {
		if _, _, sigErr := readSignatureFromTar(streams[0].decompressed); sigErr != nil {
			return nil, -1, nil, fmt.Errorf("invalid apk signature stream: %w", sigErr)
		}
	}
	if len(streams) > controlIdx+2 {
		return nil, -1, nil, fmt.Errorf("unexpected trailing gzip streams in apk (got %d, max %d)", len(streams), controlIdx+2)
	}
	return streams, controlIdx, pkgInfoBytes, nil
}

func verifyControlChecksum(controlRaw []byte, expected string) error {
	var (
		got  []byte
		want []byte
		err  error
	)
	switch {
	case strings.HasPrefix(expected, "Q1"):
		want, err = base64.StdEncoding.DecodeString(strings.TrimPrefix(expected, "Q1"))
		if err != nil {
			return fmt.Errorf("decode Q1 checksum %q: %w", expected, err)
		}
		sum := sha1.Sum(controlRaw)
		got = sum[:]
	case strings.HasPrefix(expected, "Q2"):
		want, err = base64.StdEncoding.DecodeString(strings.TrimPrefix(expected, "Q2"))
		if err != nil {
			return fmt.Errorf("decode Q2 checksum %q: %w", expected, err)
		}
		sum := sha256.Sum256(controlRaw)
		got = sum[:]
	default:
		return fmt.Errorf("unsupported apk checksum format %q", expected)
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("apk control checksum mismatch (want %s)", expected)
	}
	return nil
}

func readFileFromTar(tarBytes []byte, target string) ([]byte, bool, error) {
	tr := tar.NewReader(bytes.NewReader(tarBytes))
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		if fsutil.CleanArchivePath(hdr.Name) == target && hdr.Typeflag == tar.TypeReg {
			b, err := io.ReadAll(tr)
			if err != nil {
				return nil, false, err
			}
			return b, true, nil
		}
	}
}

func parsePKGInfoDataHash(pkgInfo []byte) string {
	for line := range strings.SplitSeq(string(pkgInfo), "\n") {
		line = strings.TrimSpace(line)
		if key, val, ok := strings.Cut(line, "="); ok {
			if strings.TrimSpace(key) == "datahash" {
				return strings.TrimSpace(val)
			}
		}
	}
	return ""
}
