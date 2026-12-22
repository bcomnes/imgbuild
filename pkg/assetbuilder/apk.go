package assetbuilder

import (
	"archive/tar"
	"bufio"
	"bytes"
	"cmp"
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

	"github.com/bcomnes/imgbuild/pkg/fsutil"
	"github.com/bcomnes/imgbuild/pkg/progress"
)

// DefaultAlpineMirror is the base URL for Alpine Linux package repositories.
const DefaultAlpineMirror = "https://dl-cdn.alpinelinux.org/alpine"

// DefaultAlpineVersion is the pinned Alpine Linux release branch used to assemble microVM assets.
const DefaultAlpineVersion = "v3.25"

// DefaultAPKIndexTTL is the duration a cached APKINDEX.tar.gz is reused before conditional revalidation.
const DefaultAPKIndexTTL = 24 * time.Hour

// APKPackage holds metadata parsed from an Alpine APKINDEX entry.
type APKPackage struct {
	// Name is the Alpine package name (P: field, e.g. "parted").
	Name string
	// Version is the Alpine package version and release (V: field, e.g. "3.6-r3").
	Version string
	// Arch is the Alpine architecture (A: field, e.g. "x86_64", "aarch64", or "noarch").
	Arch string
	// Repo is the Alpine repository name ("main" or "community").
	Repo string
	// Checksum is the Alpine C: control stream checksum (e.g. "Q1..." or "Q2...").
	Checksum string
	// Depends lists raw Alpine dependency tokens from the D: field (may include version constraints or conflicts).
	Depends []string
	// Provides lists raw capability/shared-library tokens from the p: field.
	Provides []string
}

// Filename returns the .apk filename (e.g. "parted-3.6-r3.apk").
func (p APKPackage) Filename() string {
	return fmt.Sprintf("%s-%s.apk", p.Name, p.Version)
}

// APKIndex indexes Alpine packages by name and provided capabilities (including shared libraries).
type APKIndex struct {
	// ByName maps package names to their parsed APKPackage entries.
	ByName map[string]APKPackage
	// ByProvide maps provided capability/soname tokens (with version constraints stripped) to the providing package.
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
	// ForceRevalidate skips the fresh-TTL short-circuit and always performs a
	// conditional upstream revalidation (If-None-Match / If-Modified-Since).
	ForceRevalidate bool
	// Log optionally receives cache revalidation warnings.
	Log io.Writer
	// DownloadProgress optionally receives structured download updates.
	DownloadProgress progress.Reporter

	nowFn func() time.Time
}

// AlpineRepo configures Alpine Linux repository access, RSA signature verification,
// caching, and logging. It is embedded by BuildOptions and pkg/keysync.Options.
type AlpineRepo struct {
	// AlpineMirror overrides DefaultAlpineMirror.
	AlpineMirror string
	// AlpineVersion overrides DefaultAlpineVersion.
	AlpineVersion string
	// CacheDir optionally caches downloaded Alpine .apk packages and APKINDEX files across runs.
	CacheDir string
	// APKIndexKeys optionally overrides DefaultAlpineKeys for RSA signature verification.
	APKIndexKeys map[string]*rsa.PublicKey
	// APKIndexTTL optionally overrides DefaultAPKIndexTTL for cached APKINDEX revalidation.
	APKIndexTTL time.Duration
	// HTTPClient optionally overrides http.DefaultClient.
	HTTPClient *http.Client
	// Log receives progress messages and cache revalidation warnings.
	Log io.Writer
	// DownloadProgress optionally receives structured download updates.
	DownloadProgress progress.Reporter
}

// EffectiveMirror returns r.AlpineMirror or DefaultAlpineMirror when unset.
func (r AlpineRepo) EffectiveMirror() string {
	return cmp.Or(r.AlpineMirror, DefaultAlpineMirror)
}

// EffectiveVersion returns r.AlpineVersion or DefaultAlpineVersion when unset.
func (r AlpineRepo) EffectiveVersion() string {
	return cmp.Or(r.AlpineVersion, DefaultAlpineVersion)
}

// FetchIndex downloads, verifies, caches, and parses APKINDEX.tar.gz for alpineArch and repos.
func (r AlpineRepo) FetchIndex(ctx context.Context, alpineArch string, repos []string, forceRevalidate bool) (*APKIndex, error) {
	return FetchAPKIndexWithOptions(ctx, r.EffectiveMirror(), r.EffectiveVersion(), alpineArch, repos, FetchAPKIndexOptions{
		HTTPClient:       r.HTTPClient,
		CacheDir:         r.CacheDir,
		Keys:             r.APKIndexKeys,
		TTL:              r.APKIndexTTL,
		ForceRevalidate:  forceRevalidate,
		Log:              r.Log,
		DownloadProgress: r.DownloadProgress,
	})
}

// DownloadAPK downloads, verifies, and caches pkg for alpineArch from r.
func (r AlpineRepo) DownloadAPK(ctx context.Context, alpineArch string, pkg APKPackage) ([]byte, error) {
	return downloadAPK(ctx, r.HTTPClient, r.EffectiveMirror(), r.EffectiveVersion(), alpineArch, pkg, r.CacheDir, r.DownloadProgress)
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
	if i := strings.IndexAny(token, "=<>~"); i >= 0 {
		return token[:i]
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
	client := cmp.Or(opts.HTTPClient, http.DefaultClient)
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = DefaultAPKIndexTTL
	}
	nowFn := opts.nowFn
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
		data, indexText, err := fetchVerifiedRepoIndex(ctx, client, mirror, version, alpineArch, repo, opts.CacheDir, keys, ttl, opts.ForceRevalidate, nowFn, opts.Log, opts.DownloadProgress)
		if err != nil {
			return nil, err
		}
		_, _ = digestHasher.Write([]byte(repo))
		_, _ = digestHasher.Write([]byte{0})
		_, _ = digestHasher.Write(data)
		_, _ = digestHasher.Write([]byte{0})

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
	forceRevalidate bool,
	nowFn func() time.Time,
	log io.Writer,
	report progress.Reporter,
) (rawGZ, indexText []byte, err error) {
	now := nowFn().UTC()
	var (
		cachedPath      string
		metaPath        string
		cachedData      []byte
		cachedIndexText []byte
		meta            apkIndexCacheMeta
		hasValid        bool
	)

	if cacheDir != "" {
		cachedPath = filepath.Join(cacheDir, version, alpineArch, repo, "APKINDEX.tar.gz")
		metaPath = cachedPath + ".meta.json"
		if b, err := os.ReadFile(cachedPath); err == nil && len(b) > 0 {
			if text, err := verifyAndExtractAPKIndex(b, keys); err == nil {
				cachedData = b
				cachedIndexText = text
				hasValid = true
				meta = readAPKIndexMeta(metaPath, cachedPath)
				if !forceRevalidate && !meta.FetchedAt.IsZero() && now.Sub(meta.FetchedAt) < ttl {
					return cachedData, cachedIndexText, nil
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
		return nil, nil, err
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
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if hasValid {
			logf(log, "warning: failed to revalidate APKINDEX (%s); reusing verified cache: %v\n", repo, err)
			return cachedData, cachedIndexText, nil
		}
		return nil, nil, fmt.Errorf("fetch %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && hasValid {
		meta.FetchedAt = now
		meta.ETag = cmp.Or(resp.Header.Get("ETag"), meta.ETag)
		meta.LastModified = cmp.Or(resp.Header.Get("Last-Modified"), meta.LastModified)
		writeAPKIndexMeta(metaPath, meta)
		return cachedData, cachedIndexText, nil
	}

	if resp.StatusCode != http.StatusOK {
		if hasValid && ctx.Err() == nil {
			logf(log, "warning: HTTP %d revalidating APKINDEX (%s); reusing verified cache\n", resp.StatusCode, repo)
			return cachedData, cachedIndexText, nil
		}
		return nil, nil, fmt.Errorf("fetch %s: HTTP %d", url, resp.StatusCode)
	}

	data, err := progress.New(repo+"/APKINDEX.tar.gz", resp.ContentLength, report).ReadAll(resp.Body)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if hasValid {
			logf(log, "warning: failed reading APKINDEX (%s); reusing verified cache: %v\n", repo, err)
			return cachedData, cachedIndexText, nil
		}
		return nil, nil, fmt.Errorf("read %s: %w", url, err)
	}

	indexText, err = verifyAndExtractAPKIndex(data, keys)
	if err != nil {
		return nil, nil, fmt.Errorf("verify %s: %w", url, err)
	}

	if cachedPath != "" {
		if err := fsutil.WriteFileAtomic(cachedPath, data, 0o644); err == nil {
			writeAPKIndexMeta(metaPath, apkIndexCacheMeta{
				ETag:         resp.Header.Get("ETag"),
				LastModified: resp.Header.Get("Last-Modified"),
				FetchedAt:    now,
			})
		}
	}
	return data, indexText, nil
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
		_ = fsutil.WriteFileAtomic(metaPath, b, 0o644)
	}
}

// DownloadAPK downloads an .apk package, verifies its checksum against pkg.Checksum
// and .PKGINFO datahash, and caches it under cacheDir if non-empty.
func DownloadAPK(ctx context.Context, client *http.Client, mirror, version, alpineArch string, pkg APKPackage, cacheDir string) ([]byte, error) {
	return downloadAPK(ctx, client, mirror, version, alpineArch, pkg, cacheDir, nil)
}

func downloadAPK(ctx context.Context, client *http.Client, mirror, version, alpineArch string, pkg APKPackage, cacheDir string, report progress.Reporter) ([]byte, error) {
	client = cmp.Or(client, http.DefaultClient)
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
	data, err := httpGetBytes(ctx, client, url, pkg.Filename(), report)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	if err := VerifyAPKChecksum(data, pkg.Checksum); err != nil {
		return nil, fmt.Errorf("verify %s: %w", pkg.Filename(), err)
	}

	if cached != "" {
		_ = fsutil.WriteFileAtomic(cached, data, 0o644)
	}
	return data, nil
}

// APKFileHandler is invoked by ExtractAPK for each non-metadata filesystem entry inside
// an .apk data stream. For tar.TypeReg entries, data contains the file contents; for directories,
// symlinks, and hard links, data is nil. Returning a non-nil error aborts extraction.
type APKFileHandler func(hdr *tar.Header, data []byte) error

// ExtractAPK extracts filesystem entries strictly from the data stream (the stream
// following the .PKGINFO control stream) of an Alpine .apk file, skipping metadata
// entries starting with "." and invoking handler for each entry.
func ExtractAPK(apkBytes []byte, handler APKFileHandler) error {
	streams, controlIdx, _, err := splitAndValidateAPKStreams(apkBytes)
	if err != nil {
		return err
	}
	if controlIdx+1 >= len(streams) {
		return nil
	}

	tr := tar.NewReader(bytes.NewReader(streams[controlIdx+1].decompressed))
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read apk tar entry: %w", err)
		}

		clean := fsutil.CleanArchivePath(hdr.Name)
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
	return nil
}

func httpGetBytes(ctx context.Context, client *http.Client, url, label string, report progress.Reporter) ([]byte, error) {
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
	return progress.New(label, resp.ContentLength, report).ReadAll(resp.Body)
}
