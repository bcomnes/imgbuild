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
)

// Official Alpine Linux release RSA public keys from alpine-keys (v3.25) for x86_64 and aarch64.
var defaultAlpineKeyPEMs = map[string]string{
	"alpine-devel@lists.alpinelinux.org-58199dcc.rsa.pub": `-----BEGIN PUBLIC KEY-----
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA3v8/ye/V/t5xf4JiXLXa
hWFRozsnmn3hobON20GdmkrzKzO/eUqPOKTpg2GtvBhK30fu5oY5uN2ORiv2Y2ht
eLiZ9HVz3XP8Fm9frha60B7KNu66FO5P2o3i+E+DWTPqqPcCG6t4Znk2BypILcit
wiPKTsgbBQR2qo/cO01eLLdt6oOzAaF94NH0656kvRewdo6HG4urbO46tCAizvCR
CA7KGFMyad8WdKkTjxh8YLDLoOCtoZmXmQAiwfRe9pKXRH/XXGop8SYptLqyVVQ+
tegOD9wRs2tOlgcLx4F/uMzHN7uoho6okBPiifRX+Pf38Vx+ozXh056tjmdZkCaV
aQIDAQAB
-----END PUBLIC KEY-----`,
	"alpine-devel@lists.alpinelinux.org-616ae350.rsa.pub": `-----BEGIN PUBLIC KEY-----
MIICIjANBgkqhkiG9w0BAQEFAAOCAg8AMIICCgKCAgEAyduVzi1mWm+lYo2Tqt/0
XkCIWrDNP1QBMVPrE0/ZlU2bCGSoo2Z9FHQKz/mTyMRlhNqTfhJ5qU3U9XlyGOPJ
piM+b91g26pnpXJ2Q2kOypSgOMOPA4cQ42PkHBEqhuzssfj9t7x47ppS94bboh46
xLSDRff/NAbtwTpvhStV3URYkxFG++cKGGa5MPXBrxIp+iZf9GnuxVdST5PGiVGP
ODL/b69sPJQNbJHVquqUTOh5Ry8uuD2WZuXfKf7/C0jC/ie9m2+0CttNu9tMciGM
EyKG1/Xhk5iIWO43m4SrrT2WkFlcZ1z2JSf9Pjm4C2+HovYpihwwdM/OdP8Xmsnr
DzVB4YvQiW+IHBjStHVuyiZWc+JsgEPJzisNY0Wyc/kNyNtqVKpX6dRhMLanLmy+
f53cCSI05KPQAcGj6tdL+D60uKDkt+FsDa0BTAobZ31OsFVid0vCXtsbplNhW1IF
HwsGXBTVcfXg44RLyL8Lk/2dQxDHNHzAUslJXzPxaHBLmt++2COa2EI1iWlvtznk
Ok9WP8SOAIj+xdqoiHcC4j72BOVVgiITIJNHrbppZCq6qPR+fgXmXa+sDcGh30m6
9Wpbr28kLMSHiENCWTdsFij+NQTd5S47H7XTROHnalYDuF1RpS+DpQidT5tUimaT
JZDr++FjKrnnijbyNF8b98UCAwEAAQ==
-----END PUBLIC KEY-----`,
	"alpine-devel@lists.alpinelinux.org-4a6a0840.rsa.pub": `-----BEGIN PUBLIC KEY-----
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA1yHJxQgsHQREclQu4Ohe
qxTxd1tHcNnvnQTu/UrTky8wWvgXT+jpveroeWWnzmsYlDI93eLI2ORakxb3gA2O
Q0Ry4ws8vhaxLQGC74uQR5+/yYrLuTKydFzuPaS1dK19qJPXB8GMdmFOijnXX4SA
jixuHLe1WW7kZVtjL7nufvpXkWBGjsfrvskdNA/5MfxAeBbqPgaq0QMEfxMAn6/R
L5kNepi/Vr4S39Xvf2DzWkTLEK8pcnjNkt9/aafhWqFVW7m3HCAII6h/qlQNQKSo
GuH34Q8GsFG30izUENV9avY7hSLq7nggsvknlNBZtFUcmGoQrtx3FmyYsIC8/R+B
ywIDAQAB
-----END PUBLIC KEY-----`,
	"alpine-devel@lists.alpinelinux.org-5261cecb.rsa.pub": `-----BEGIN PUBLIC KEY-----
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAwlzMkl7b5PBdfMzGdCT0
cGloRr5xGgVmsdq5EtJvFkFAiN8Ac9MCFy/vAFmS8/7ZaGOXoCDWbYVLTLOO2qtX
yHRl+7fJVh2N6qrDDFPmdgCi8NaE+3rITWXGrrQ1spJ0B6HIzTDNEjRKnD4xyg4j
g01FMcJTU6E+V2JBY45CKN9dWr1JDM/nei/Pf0byBJlMp/mSSfjodykmz4Oe13xB
Ca1WTwgFykKYthoLGYrmo+LKIGpMoeEbY1kuUe04UiDe47l6Oggwnl+8XD1MeRWY
sWgj8sF4dTcSfCMavK4zHRFFQbGp/YFJ/Ww6U9lA3Vq0wyEI6MCMQnoSMFwrbgZw
wwIDAQAB
-----END PUBLIC KEY-----`,
	"alpine-devel@lists.alpinelinux.org-6165ee59.rsa.pub": `-----BEGIN PUBLIC KEY-----
MIICIjANBgkqhkiG9w0BAQEFAAOCAg8AMIICCgKCAgEAutQkua2CAig4VFSJ7v54
ALyu/J1WB3oni7qwCZD3veURw7HxpNAj9hR+S5N/pNeZgubQvJWyaPuQDm7PTs1+
tFGiYNfAsiibX6Rv0wci3M+z2XEVAeR9Vzg6v4qoofDyoTbovn2LztaNEjTkB+oK
tlvpNhg1zhou0jDVYFniEXvzjckxswHVb8cT0OMTKHALyLPrPOJzVtM9C1ew2Nnc
3848xLiApMu3NBk0JqfcS3Bo5Y2b1FRVBvdt+2gFoKZix1MnZdAEZ8xQzL/a0YS5
Hd0wj5+EEKHfOd3A75uPa/WQmA+o0cBFfrzm69QDcSJSwGpzWrD1ScH3AK8nWvoj
v7e9gukK/9yl1b4fQQ00vttwJPSgm9EnfPHLAtgXkRloI27H6/PuLoNvSAMQwuCD
hQRlyGLPBETKkHeodfLoULjhDi1K2gKJTMhtbnUcAA7nEphkMhPWkBpgFdrH+5z4
Lxy+3ek0cqcI7K68EtrffU8jtUj9LFTUC8dERaIBs7NgQ/LfDbDfGh9g6qVj1hZl
k9aaIPTm/xsi8v3u+0qaq7KzIBc9s59JOoA8TlpOaYdVgSQhHHLBaahOuAigH+VI
isbC9vmqsThF2QdDtQt37keuqoda2E6sL7PUvIyVXDRfwX7uMDjlzTxHTymvq2Ck
htBqojBnThmjJQFgZXocHG8CAwEAAQ==
-----END PUBLIC KEY-----`,
}

// DefaultAlpineKeys returns the parsed official Alpine Linux RSA release signing keys.
func DefaultAlpineKeys() (map[string]*rsa.PublicKey, error) {
	keys := make(map[string]*rsa.PublicKey, len(defaultAlpineKeyPEMs))
	for name, pemStr := range defaultAlpineKeyPEMs {
		pub, err := parseRSAPublicKeyPEM([]byte(pemStr))
		if err != nil {
			return nil, fmt.Errorf("parse bundled Alpine key %s: %w", name, err)
		}
		keys[name] = pub
	}
	return keys, nil
}

func parseRSAPublicKeyPEM(pemBytes []byte) (*rsa.PublicKey, error) {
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
	if len(keys) == 0 {
		var err error
		keys, err = DefaultAlpineKeys()
		if err != nil {
			return err
		}
	}

	streams, err := splitGzipStreams(indexGZ)
	if err != nil {
		return fmt.Errorf("split APKINDEX gzip streams: %w", err)
	}
	if len(streams) < 2 {
		return fmt.Errorf("unsigned APKINDEX.tar.gz (expected signature + index streams, got %d)", len(streams))
	}

	sigName, sigBytes, err := readSignatureFromTar(streams[0].decompressed)
	if err != nil {
		return fmt.Errorf("read APKINDEX signature: %w", err)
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
		return fmt.Errorf("unsupported Alpine signature format %q", sigName)
	}

	pub, ok := keys[keyName]
	if !ok {
		return fmt.Errorf("untrusted Alpine signing key %q", keyName)
	}
	if err := rsa.VerifyPKCS1v15(pub, hashAlgo, digest, sigBytes); err != nil {
		return fmt.Errorf("invalid Alpine signature (%s): %w", keyName, err)
	}
	return nil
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
		clean := cleanCPIOName(hdr.Name)
		if strings.HasPrefix(clean, ".SIGN.") && hdr.Typeflag == tar.TypeReg {
			b, err := io.ReadAll(tr)
			if err != nil {
				return "", nil, err
			}
			return clean, b, nil
		}
	}
	return "", nil, errors.New("no .SIGN.* entry found in signature stream")
}

// VerifyAPKChecksum verifies an Alpine .apk package's control stream against the
// signed APKINDEX C: checksum (Q1=SHA-1, Q2=SHA-256) and verifies the data stream
// against the SHA-256 datahash field inside .PKGINFO.
func VerifyAPKChecksum(apkBytes []byte, expectedChecksum string) error {
	streams, err := splitGzipStreams(apkBytes)
	if err != nil {
		return fmt.Errorf("split apk gzip streams: %w", err)
	}

	controlIdx := -1
	var pkgInfoBytes []byte
	for i, st := range streams {
		if b, ok, err := readFileFromTar(st.decompressed, ".PKGINFO"); err != nil {
			return fmt.Errorf("read apk stream %d: %w", i, err)
		} else if ok {
			controlIdx = i
			pkgInfoBytes = b
			break
		}
	}
	if controlIdx < 0 {
		return errors.New("apk missing .PKGINFO control stream")
	}

	if expectedChecksum != "" {
		if err := verifyControlChecksum(streams[controlIdx].raw, expectedChecksum); err != nil {
			return err
		}
	}

	dataHash := parsePKGInfoDataHash(pkgInfoBytes)
	if dataHash != "" {
		if controlIdx+1 >= len(streams) {
			return errors.New("apk declares datahash but is missing data stream")
		}
		sum := sha256.Sum256(streams[controlIdx+1].raw)
		got := hex.EncodeToString(sum[:])
		if !strings.EqualFold(got, dataHash) {
			return fmt.Errorf("apk data stream sha256 mismatch (got %s, want %s)", got, dataHash)
		}
	}
	return nil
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
		if cleanCPIOName(hdr.Name) == target && hdr.Typeflag == tar.TypeReg {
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
