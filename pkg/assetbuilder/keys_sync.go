package assetbuilder

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SyncAlpineKeys downloads the signature-verified alpine-keys package from opts.AlpineVersion
// (verified against the currently trusted embedded static keys) and syncs the x86_64 and aarch64
// .rsa.pub PEM files inside dstDir (defaulting to <RepoRoot>/pkg/assetbuilder/keys).
// It reports whether any key file was added, updated, or removed.
func SyncAlpineKeys(ctx context.Context, opts BuildOptions, dstDir string) (bool, error) {
	mirror := opts.AlpineMirror
	if mirror == "" {
		mirror = DefaultAlpineMirror
	}
	version := opts.AlpineVersion
	if version == "" {
		version = DefaultAlpineVersion
	}
	if dstDir == "" {
		if opts.RepoRoot == "" {
			return false, fmt.Errorf("dstDir or RepoRoot must be set")
		}
		dstDir = filepath.Join(opts.RepoRoot, "pkg", "assetbuilder", "keys")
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

	keys := make(map[string][]byte)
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
		normalized := append(bytes.TrimSpace(data), '\n')
		if _, parseErr := parseRSAPublicKeyPEM(normalized); parseErr != nil {
			return fmt.Errorf("invalid Alpine public key %s: %w", name, parseErr)
		}
		keys[filepath.Base(name)] = normalized
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("extract alpine-keys: %w", err)
	}
	if len(keys) == 0 {
		return false, fmt.Errorf("no x86_64 or aarch64 signing keys found in %s", pkg.Filename())
	}

	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return false, err
	}

	changed := false
	for name, pemBytes := range keys {
		dst := filepath.Join(dstDir, name)
		existing, err := os.ReadFile(dst)
		if err == nil && bytes.Equal(existing, pemBytes) {
			continue
		}
		if err := writeFileAtomic(dst, pemBytes, 0o644); err != nil {
			return false, fmt.Errorf("write %s: %w", dst, err)
		}
		changed = true
	}

	entries, err := os.ReadDir(dstDir)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".rsa.pub") {
			continue
		}
		if _, keep := keys[entry.Name()]; !keep {
			if err := os.Remove(filepath.Join(dstDir, entry.Name())); err != nil {
				return false, fmt.Errorf("remove retired key %s: %w", entry.Name(), err)
			}
			changed = true
		}
	}

	return changed, nil
}
