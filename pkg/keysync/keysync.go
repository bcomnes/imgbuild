// Package keysync synchronizes the embedded official Alpine Linux RSA release
// signing keys and provenance.json stored under pkg/assetbuilder/keys/.
package keysync

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bcomnes/imgbuild/pkg/assetbuilder"
	"github.com/bcomnes/imgbuild/pkg/fsutil"
)

// AlpineKeysProvenance records the source Alpine release, package version, update timestamp,
// and SHA-256 digests of the static .rsa.pub files stored in pkg/assetbuilder/keys/.
type AlpineKeysProvenance struct {
	// AlpineVersion is the Alpine release branch the keys were synced from (e.g. "v3.25").
	AlpineVersion string `json:"alpine_version"`
	// Package is the alpine-keys .apk filename used as the source (e.g. "alpine-keys-2.6-r0.apk").
	Package string `json:"package"`
	// UpdatedAt is the UTC RFC 3339 timestamp when provenance.json was last updated.
	UpdatedAt string `json:"updated_at"`
	// Keys lists the synced .rsa.pub files and their SHA-256 digests in sorted filename order.
	Keys []AlpineKeyProvenanceRef `json:"keys"`
}

// AlpineKeyProvenanceRef describes a single embedded Alpine public key file.
type AlpineKeyProvenanceRef struct {
	// Name is the key filename under pkg/assetbuilder/keys/ (e.g. "alpine-devel@lists.alpinelinux.org-616ae350.rsa.pub").
	Name string `json:"name"`
	// SHA256 is the lowercase hex SHA-256 digest of the normalized PEM file bytes.
	SHA256 string `json:"sha256"`
}

// SyncAlpineKeys downloads the signature-verified alpine-keys package from opts.AlpineVersion
// (verified against the currently trusted embedded static keys) and syncs the x86_64 and aarch64
// .rsa.pub PEM files and provenance.json inside dstDir (defaulting to <RepoRoot>/pkg/assetbuilder/keys).
// It reports whether any key file or provenance metadata changed.
func SyncAlpineKeys(ctx context.Context, opts assetbuilder.BuildOptions, dstDir string) (bool, error) {
	return syncAlpineKeys(ctx, opts, dstDir, false, time.Now)
}

// CheckAlpineKeys checks whether SyncAlpineKeys would add, update, or remove any static key
// or provenance metadata in dstDir without modifying any files on disk.
func CheckAlpineKeys(ctx context.Context, opts assetbuilder.BuildOptions, dstDir string) (bool, error) {
	return syncAlpineKeys(ctx, opts, dstDir, true, time.Now)
}

func syncAlpineKeys(ctx context.Context, opts assetbuilder.BuildOptions, dstDir string, checkOnly bool, nowFn func() time.Time) (bool, error) {
	mirror := cmp.Or(opts.AlpineMirror, assetbuilder.DefaultAlpineMirror)
	version := cmp.Or(opts.AlpineVersion, assetbuilder.DefaultAlpineVersion)
	if dstDir == "" {
		if opts.RepoRoot == "" {
			return false, fmt.Errorf("dstDir or RepoRoot must be set")
		}
		dstDir = filepath.Join(opts.RepoRoot, "pkg", "assetbuilder", "keys")
	}

	idx, err := assetbuilder.FetchAPKIndexWithOptions(ctx, mirror, version, "x86_64", []string{"main"}, assetbuilder.FetchAPKIndexOptions{
		HTTPClient:      opts.HTTPClient,
		CacheDir:        opts.CacheDir,
		Keys:            opts.APKIndexKeys,
		TTL:             opts.APKIndexTTL,
		ForceRevalidate: true,
		Log:             opts.Log,
	})
	if err != nil {
		return false, fmt.Errorf("fetch verified Alpine index for alpine-keys: %w", err)
	}

	pkg, ok := idx.ByName["alpine-keys"]
	if !ok {
		return false, fmt.Errorf("package \"alpine-keys\" not found in Alpine %s", version)
	}

	apkBytes, err := assetbuilder.DownloadAPK(ctx, opts.HTTPClient, mirror, version, "x86_64", pkg, opts.CacheDir)
	if err != nil {
		return false, err
	}

	regFiles := make(map[string][]byte)
	wantedLinks := make(map[string]string) // base name -> target archive path
	err = assetbuilder.ExtractAPK(apkBytes, func(hdr *tar.Header, data []byte) error {
		name := fsutil.CleanArchivePath(hdr.Name)
		if !strings.HasSuffix(name, ".rsa.pub") {
			return nil
		}
		isTargetArch := strings.HasPrefix(name, "usr/share/apk/keys/x86_64/") || strings.HasPrefix(name, "usr/share/apk/keys/aarch64/")
		switch hdr.Typeflag {
		case tar.TypeReg:
			copied := append([]byte(nil), data...)
			regFiles[name] = copied
			if isTargetArch {
				wantedLinks[path.Base(name)] = name
			}
		case tar.TypeSymlink:
			if isTargetArch {
				var target string
				if path.IsAbs(hdr.Linkname) {
					target = fsutil.CleanArchivePath(hdr.Linkname)
				} else {
					target = fsutil.CleanArchivePath(path.Join(path.Dir(name), hdr.Linkname))
				}
				wantedLinks[path.Base(name)] = target
			}
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("extract alpine-keys: %w", err)
	}

	keys := make(map[string][]byte, len(wantedLinks))
	for baseName, targetPath := range wantedLinks {
		data, ok := regFiles[targetPath]
		if !ok {
			return false, fmt.Errorf("signing key %s points to missing target %s in %s", baseName, targetPath, pkg.Filename())
		}
		normalized := append(bytes.TrimSpace(data), '\n')
		if _, parseErr := assetbuilder.ParseRSAPublicKeyPEM(normalized); parseErr != nil {
			return false, fmt.Errorf("invalid Alpine public key %s: %w", baseName, parseErr)
		}
		keys[baseName] = normalized
	}
	if len(keys) == 0 {
		return false, fmt.Errorf("no x86_64 or aarch64 signing keys found in %s", pkg.Filename())
	}

	if !checkOnly {
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			return false, err
		}
	}

	names := slices.Sorted(maps.Keys(keys))

	changed := false
	keyRefs := make([]AlpineKeyProvenanceRef, 0, len(names))
	for _, name := range names {
		pemBytes := keys[name]
		sum := sha256.Sum256(pemBytes)
		keyRefs = append(keyRefs, AlpineKeyProvenanceRef{
			Name:   name,
			SHA256: hex.EncodeToString(sum[:]),
		})

		dst := filepath.Join(dstDir, name)
		existing, err := os.ReadFile(dst)
		if err == nil && bytes.Equal(existing, pemBytes) {
			continue
		}
		changed = true
		if !checkOnly {
			if err := fsutil.WriteFileAtomic(dst, pemBytes, 0o644); err != nil {
				return false, fmt.Errorf("write %s: %w", dst, err)
			}
		}
	}

	if entries, err := os.ReadDir(dstDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".rsa.pub") {
				continue
			}
			if _, keep := keys[entry.Name()]; !keep {
				changed = true
				if !checkOnly {
					if err := os.Remove(filepath.Join(dstDir, entry.Name())); err != nil {
						return false, fmt.Errorf("remove retired key %s: %w", entry.Name(), err)
					}
				}
			}
		}
	} else if !os.IsNotExist(err) {
		return false, err
	}

	provPath := filepath.Join(dstDir, "provenance.json")
	provChanged := changed
	if !provChanged {
		var existingProv AlpineKeysProvenance
		raw, err := os.ReadFile(provPath)
		if err != nil || json.Unmarshal(raw, &existingProv) != nil ||
			existingProv.AlpineVersion != version ||
			existingProv.Package != pkg.Filename() ||
			!slices.Equal(existingProv.Keys, keyRefs) {
			provChanged = true
		}
	}

	if provChanged {
		changed = true
		if !checkOnly {
			prov := AlpineKeysProvenance{
				AlpineVersion: version,
				Package:       pkg.Filename(),
				UpdatedAt:     nowFn().UTC().Format(time.RFC3339),
				Keys:          keyRefs,
			}
			out, err := json.MarshalIndent(prov, "", "  ")
			if err != nil {
				return false, fmt.Errorf("marshal provenance.json: %w", err)
			}
			out = append(out, '\n')
			if err := fsutil.WriteFileAtomic(provPath, out, 0o644); err != nil {
				return false, fmt.Errorf("write %s: %w", provPath, err)
			}
		}
	}

	return changed, nil
}
