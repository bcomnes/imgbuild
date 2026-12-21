package assetbuilder

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DefaultAlpineMirror is the base URL for Alpine Linux package repositories.
const DefaultAlpineMirror = "https://dl-cdn.alpinelinux.org/alpine"

// DefaultAlpineVersion is the pinned Alpine Linux release branch used to assemble microVM assets.
const DefaultAlpineVersion = "v3.25"

// DefaultAPKIndexTTL is the duration a cached APKINDEX.tar.gz is reused before conditional revalidation.
const DefaultAPKIndexTTL = 24 * time.Hour

// APKPackage holds metadata parsed from an Alpine APKINDEX entry.
type APKPackage struct {
	Name     string
	Version  string
	Arch     string
	Repo     string // "main" or "community"
	Checksum string // Alpine C: control stream checksum (e.g. "Q1...")
	Depends  []string
	Provides []string
}

// Filename returns the .apk filename (e.g. "parted-3.6-r3.apk").
func (p APKPackage) Filename() string {
	return fmt.Sprintf("%s-%s.apk", p.Name, p.Version)
}

// APKIndex indexes Alpine packages by name and provided capabilities (including shared libraries).
type APKIndex struct {
	ByName    map[string]APKPackage
	ByProvide map[string]APKPackage
	// Digest is the lowercase hex SHA-256 across all verified APKINDEX.tar.gz streams loaded into this index.
	Digest string
}

// FetchAPKIndexOptions configures APKINDEX fetching, signature verification, and cache revalidation.
type FetchAPKIndexOptions struct {
	// HTTPClient optionally overrides http.DefaultClient.
	HTTPClient *http.Client
	// CacheDir optionally caches verified APKINDEX.tar.gz files across runs.
	CacheDir string
	// Keys optionally overrides DefaultAlpineKeys for RSA signature verification.
	Keys map[string]*rsa.PublicKey
	// TTL overrides DefaultAPKIndexTTL when positive.
	TTL time.Duration
	// Now optionally overrides time.Now for unit testing.
	Now func() time.Time
	// Log optionally receives cache revalidation warnings.
	Log io.Writer
}

type apkIndexCacheMeta struct {
	ETag         string    `json:"etag,omitempty"`
	LastModified string    `json:"last_modified,omitempty"`
	FetchedAt    time.Time `json:"fetched_at"`
}

// ParseAPKIndex parses raw APKINDEX text for a given repository ("main" or "community").
func ParseAPKIndex(content, repo string, idx *APKIndex) {
	if idx.ByName == nil {
		idx.ByName = make(map[string]APKPackage)
	}
	if idx.ByProvide == nil {
		idx.ByProvide = make(map[string]APKPackage)
	}

	var cur APKPackage
	flush := func() {
		if cur.Name == "" {
			return
		}
		cur.Repo = repo
		if _, exists := idx.ByName[cur.Name]; !exists {
			idx.ByName[cur.Name] = cur
		}
		for _, prov := range cur.Provides {
			key := stripAPKConstraint(prov)
			if key != "" {
				if _, exists := idx.ByProvide[key]; !exists {
					idx.ByProvide[key] = cur
				}
			}
		}
		cur = APKPackage{}
	}

	scanner := bufio.NewScanner(strings.NewReader(content))
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			flush()
			continue
		}
		if len(line) < 2 || line[1] != ':' {
			continue
		}
		val := line[2:]
		switch line[0] {
		case 'C':
			cur.Checksum = val
		case 'P':
			cur.Name = val
		case 'V':
			cur.Version = val
		case 'A':
			cur.Arch = val
		case 'D':
			cur.Depends = strings.Fields(val)
		case 'p':
			cur.Provides = strings.Fields(val)
		}
	}
	flush()
}

// ResolveDependencies recursively resolves rootNames and all transitive dependencies
// (including shared libraries and virtual provides) using idx.
func (idx *APKIndex) ResolveDependencies(rootNames []string) ([]APKPackage, error) {
	visited := make(map[string]bool)
	var resolved []APKPackage

	var visit func(token string) error
	visit = func(token string) error {
		if strings.HasPrefix(token, "!") {
			// Conflict specifier, not a requirement.
			return nil
		}
		key := stripAPKConstraint(token)
		if key == "" {
			return nil
		}

		pkg, ok := idx.ByName[key]
		if !ok {
			pkg, ok = idx.ByProvide[key]
		}
		if !ok {
			return fmt.Errorf("unresolved Alpine package or provide %q", token)
		}
		if visited[pkg.Name] {
			return nil
		}
		visited[pkg.Name] = true
		resolved = append(resolved, pkg)

		for _, dep := range pkg.Depends {
			if err := visit(dep); err != nil {
				return fmt.Errorf("dependency of %s: %w", pkg.Name, err)
			}
		}
		return nil
	}

	for _, name := range rootNames {
		if err := visit(name); err != nil {
			return nil, err
		}
	}
	return resolved, nil
}

func stripAPKConstraint(token string) string {
	for i := range len(token) {
		switch token[i] {
		case '=', '<', '>', '~':
			return token[:i]
		}
	}
	return token
}

// FetchAPKIndex downloads, verifies, and parses APKINDEX.tar.gz for the requested Alpine repositories.
// Cached indexes are reused within DefaultAPKIndexTTL and conditionally revalidated thereafter,
// falling back to a verified cached index when offline.
func FetchAPKIndex(ctx context.Context, client *http.Client, mirror, version, alpineArch string, repos []string, cacheDir string) (*APKIndex, error) {
	return FetchAPKIndexWithOptions(ctx, mirror, version, alpineArch, repos, FetchAPKIndexOptions{
		HTTPClient: client,
		CacheDir:   cacheDir,
	})
}

// FetchAPKIndexWithOptions downloads, RSA-verifies, caches with TTL/conditional revalidation,
// and parses APKINDEX.tar.gz for the requested Alpine repositories.
func FetchAPKIndexWithOptions(ctx context.Context, mirror, version, alpineArch string, repos []string, opts FetchAPKIndexOptions) (*APKIndex, error) {
	client := opts.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = DefaultAPKIndexTTL
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	keys := opts.Keys
	if len(keys) == 0 {
		var err error
		keys, err = DefaultAlpineKeys()
		if err != nil {
			return nil, err
		}
	}

	idx := &APKIndex{}
	digestHasher := sha256.New()

	for _, repo := range repos {
		data, err := fetchVerifiedRepoIndex(ctx, client, mirror, version, alpineArch, repo, opts.CacheDir, keys, ttl, nowFn, opts.Log)
		if err != nil {
			return nil, err
		}
		_, _ = digestHasher.Write([]byte(repo))
		_, _ = digestHasher.Write([]byte{0})
		_, _ = digestHasher.Write(data)
		_, _ = digestHasher.Write([]byte{0})

		indexText, err := extractFileFromTarGZ(data, "APKINDEX")
		if err != nil {
			return nil, fmt.Errorf("read APKINDEX (%s): %w", repo, err)
		}
		ParseAPKIndex(string(indexText), repo, idx)
	}
	idx.Digest = hex.EncodeToString(digestHasher.Sum(nil))
	return idx, nil
}

func fetchVerifiedRepoIndex(
	ctx context.Context,
	client *http.Client,
	mirror, version, alpineArch, repo, cacheDir string,
	keys map[string]*rsa.PublicKey,
	ttl time.Duration,
	nowFn func() time.Time,
	log io.Writer,
) ([]byte, error) {
	now := nowFn().UTC()
	var (
		cachedPath string
		metaPath   string
		cachedData []byte
		meta       apkIndexCacheMeta
		hasValid   bool
	)

	if cacheDir != "" {
		cachedPath = filepath.Join(cacheDir, version, alpineArch, repo, "APKINDEX.tar.gz")
		metaPath = cachedPath + ".meta.json"
		if b, err := os.ReadFile(cachedPath); err == nil && len(b) > 0 {
			if err := VerifyAPKIndexSignature(b, keys); err == nil {
				cachedData = b
				hasValid = true
				meta = readAPKIndexMeta(metaPath, cachedPath)
				if !meta.FetchedAt.IsZero() && now.Sub(meta.FetchedAt) < ttl {
					return cachedData, nil
				}
			} else {
				logf(log, "warning: cached APKINDEX (%s) failed signature check; re-fetching: %v\n", repo, err)
				_ = os.Remove(cachedPath)
				_ = os.Remove(metaPath)
			}
		}
	}

	url := fmt.Sprintf("%s/%s/%s/%s/APKINDEX.tar.gz", strings.TrimRight(mirror, "/"), version, repo, alpineArch)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if hasValid {
		if meta.ETag != "" {
			req.Header.Set("If-None-Match", meta.ETag)
		}
		if meta.LastModified != "" {
			req.Header.Set("If-Modified-Since", meta.LastModified)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		if hasValid {
			logf(log, "warning: failed to revalidate APKINDEX (%s); reusing verified cache: %v\n", repo, err)
			return cachedData, nil
		}
		return nil, fmt.Errorf("fetch %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && hasValid {
		meta.FetchedAt = now
		if etag := resp.Header.Get("ETag"); etag != "" {
			meta.ETag = etag
		}
		if lm := resp.Header.Get("Last-Modified"); lm != "" {
			meta.LastModified = lm
		}
		writeAPKIndexMeta(metaPath, meta)
		return cachedData, nil
	}

	if resp.StatusCode != http.StatusOK {
		if hasValid {
			logf(log, "warning: HTTP %d revalidating APKINDEX (%s); reusing verified cache\n", resp.StatusCode, repo)
			return cachedData, nil
		}
		return nil, fmt.Errorf("fetch %s: HTTP %d", url, resp.StatusCode)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		if hasValid {
			logf(log, "warning: failed reading APKINDEX (%s); reusing verified cache: %v\n", repo, err)
			return cachedData, nil
		}
		return nil, fmt.Errorf("read %s: %w", url, err)
	}

	if err := VerifyAPKIndexSignature(data, keys); err != nil {
		return nil, fmt.Errorf("verify %s: %w", url, err)
	}

	if cachedPath != "" {
		if err := os.MkdirAll(filepath.Dir(cachedPath), 0o755); err == nil {
			_ = writeFileAtomic(cachedPath, data, 0o644)
			writeAPKIndexMeta(metaPath, apkIndexCacheMeta{
				ETag:         resp.Header.Get("ETag"),
				LastModified: resp.Header.Get("Last-Modified"),
				FetchedAt:    now,
			})
		}
	}
	return data, nil
}

func readAPKIndexMeta(metaPath, cachedPath string) apkIndexCacheMeta {
	if raw, err := os.ReadFile(metaPath); err == nil {
		var m apkIndexCacheMeta
		if json.Unmarshal(raw, &m) == nil {
			return m
		}
	}
	if info, err := os.Stat(cachedPath); err == nil {
		return apkIndexCacheMeta{FetchedAt: info.ModTime().UTC()}
	}
	return apkIndexCacheMeta{}
}

func writeAPKIndexMeta(metaPath string, meta apkIndexCacheMeta) {
	if metaPath == "" {
		return
	}
	if b, err := json.Marshal(meta); err == nil {
		_ = writeFileAtomic(metaPath, b, 0o644)
	}
}

func writeFileAtomic(dst string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".apk-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// DownloadAPK downloads an .apk package, verifies its checksum against pkg.Checksum
// and .PKGINFO datahash, and caches it under cacheDir if non-empty.
func DownloadAPK(ctx context.Context, client *http.Client, mirror, version, alpineArch string, pkg APKPackage, cacheDir string) ([]byte, error) {
	if client == nil {
		client = http.DefaultClient
	}
	var cached string
	if cacheDir != "" {
		cached = filepath.Join(cacheDir, version, alpineArch, pkg.Repo, pkg.Filename())
		if data, err := os.ReadFile(cached); err == nil && len(data) > 0 {
			if err := VerifyAPKChecksum(data, pkg.Checksum); err == nil {
				return data, nil
			}
			_ = os.Remove(cached)
		}
	}

	url := fmt.Sprintf("%s/%s/%s/%s/%s", strings.TrimRight(mirror, "/"), version, pkg.Repo, alpineArch, pkg.Filename())
	data, err := httpGetBytes(ctx, client, url)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	if err := VerifyAPKChecksum(data, pkg.Checksum); err != nil {
		return nil, fmt.Errorf("verify %s: %w", pkg.Filename(), err)
	}

	if cached != "" {
		if err := os.MkdirAll(filepath.Dir(cached), 0o755); err == nil {
			_ = writeFileAtomic(cached, data, 0o644)
		}
	}
	return data, nil
}

// APKFileHandler is invoked for each non-metadata entry inside an .apk archive.
type APKFileHandler func(hdr *tar.Header, data []byte) error

// ExtractAPK iterates over all concatenated gzip/tar streams inside an Alpine .apk file,
// skipping APK metadata files (entries starting with ".") and invoking handler for each filesystem entry.
func ExtractAPK(apkBytes []byte, handler APKFileHandler) error {
	br := bufio.NewReader(bytes.NewReader(apkBytes))
	gz, err := gzip.NewReader(br)
	if err != nil {
		return fmt.Errorf("open apk gzip stream: %w", err)
	}
	defer gz.Close()

	for {
		gz.Multistream(false)
		tr := tar.NewReader(gz)
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return fmt.Errorf("read apk tar entry: %w", err)
			}

			clean := cleanCPIOName(hdr.Name)
			if clean == "" || strings.HasPrefix(clean, ".") {
				continue
			}

			var data []byte
			if hdr.Typeflag == tar.TypeReg {
				data, err = io.ReadAll(tr)
				if err != nil {
					return fmt.Errorf("read apk file %s: %w", clean, err)
				}
			}

			if err := handler(hdr, data); err != nil {
				return err
			}
		}

		// Drain remaining padding and gzip trailer bytes so br is aligned at the next stream header.
		if _, err := io.Copy(io.Discard, gz); err != nil {
			return fmt.Errorf("drain apk gzip stream: %w", err)
		}

		if err := gz.Reset(br); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return fmt.Errorf("advance apk gzip stream: %w", err)
		}
	}
	return nil
}

func extractFileFromTarGZ(gzBytes []byte, targetName string) ([]byte, error) {
	br := bufio.NewReader(bytes.NewReader(gzBytes))
	gz, err := gzip.NewReader(br)
	if err != nil {
		return nil, err
	}
	defer gz.Close()

	for {
		gz.Multistream(false)
		tr := tar.NewReader(gz)
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, err
			}
			if cleanCPIOName(hdr.Name) == targetName {
				return io.ReadAll(tr)
			}
		}
		_, _ = io.Copy(io.Discard, gz)
		if err := gz.Reset(br); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
	}
	return nil, fmt.Errorf("file %q not found in tar.gz", targetName)
}

func httpGetBytes(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	return io.ReadAll(resp.Body)
}
