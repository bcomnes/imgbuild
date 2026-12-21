package assetbuilder

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// SyncAlpineKeys downloads the signature-verified alpine-keys package from opts.AlpineVersion
// (verified against the currently trusted static keys) and writes the x86_64 and aarch64
// RSA public keys into dstPath. It reports whether dstPath changed.
func SyncAlpineKeys(ctx context.Context, opts BuildOptions, dstPath string) (bool, error) {
	mirror := opts.AlpineMirror
	if mirror == "" {
		mirror = DefaultAlpineMirror
	}
	version := opts.AlpineVersion
	if version == "" {
		version = DefaultAlpineVersion
	}
	if dstPath == "" {
		if opts.RepoRoot == "" {
			return false, fmt.Errorf("dstPath or RepoRoot must be set")
		}
		dstPath = filepath.Join(opts.RepoRoot, "pkg", "assetbuilder", "alpine_keys.go")
	}

	idx, err := FetchAPKIndexWithOptions(ctx, mirror, version, "x86_64", []string{"main"}, FetchAPKIndexOptions{
		HTTPClient: opts.HTTPClient,
		CacheDir:   opts.CacheDir,
		Keys:       opts.APKIndexKeys,
		TTL:        opts.APKIndexTTL,
		Log:        opts.Log,
	})
	if err != nil {
		return false, fmt.Errorf("fetch verified Alpine index for alpine-keys: %w", err)
	}

	pkg, ok := idx.ByName["alpine-keys"]
	if !ok {
		return false, fmt.Errorf("package \"alpine-keys\" not found in Alpine %s", version)
	}

	apkBytes, err := DownloadAPK(ctx, opts.HTTPClient, mirror, version, "x86_64", pkg, opts.CacheDir)
	if err != nil {
		return false, err
	}

	keys := make(map[string]string)
	err = ExtractAPK(apkBytes, func(hdr *tar.Header, data []byte) error {
		if hdr.Typeflag != tar.TypeReg {
			return nil
		}
		name := cleanCPIOName(hdr.Name)
		if !strings.HasSuffix(name, ".rsa.pub") {
			return nil
		}
		if !strings.HasPrefix(name, "usr/share/apk/keys/x86_64/") && !strings.HasPrefix(name, "usr/share/apk/keys/aarch64/") {
			return nil
		}
		pemStr := strings.TrimSpace(string(data))
		if _, parseErr := parseRSAPublicKeyPEM([]byte(pemStr)); parseErr != nil {
			return fmt.Errorf("invalid Alpine public key %s: %w", name, parseErr)
		}
		keys[filepath.Base(name)] = pemStr
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("extract alpine-keys: %w", err)
	}
	if len(keys) == 0 {
		return false, fmt.Errorf("no x86_64 or aarch64 signing keys found in %s", pkg.Filename())
	}

	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)

	var buf bytes.Buffer
	buf.WriteString("package assetbuilder\n\n")
	buf.WriteString("// Official Alpine Linux release RSA public keys from alpine-keys for x86_64 and aarch64.\n")
	buf.WriteString("var defaultAlpineKeyPEMs = map[string]string{\n")
	for _, name := range names {
		fmt.Fprintf(&buf, "\t%q: `%s`,\n", name, keys[name])
	}
	buf.WriteString("}\n")

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return false, fmt.Errorf("format generated alpine_keys.go: %w", err)
	}

	existing, err := os.ReadFile(dstPath)
	if err == nil && bytes.Equal(existing, formatted) {
		return false, nil
	}

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return false, err
	}
	if err := writeFileAtomic(dstPath, formatted, 0o644); err != nil {
		return false, fmt.Errorf("write %s: %w", dstPath, err)
	}
	return true, nil
}
