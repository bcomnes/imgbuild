package imgbuild

import (
	"bufio"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/bcomnes/imgbuild/pkg/fsutil"
)

// DownloadOptions configures base image fetching and caching.
type DownloadOptions struct {
	// CacheDir is the root cache directory (images are stored under <CacheDir>/images).
	CacheDir string
	// HTTPClient optionally overrides the default HTTP client.
	HTTPClient *http.Client
	// Runner executes external decompression tools (such as xz or custom unarchive_cmd).
	Runner CommandRunner
	// Log receives progress messages.
	Log io.Writer
}

// ChecksumSpec holds a resolved checksum algorithm and lowercase hex digest.
type ChecksumSpec struct {
	// Algo is one of "sha256", "sha512", "md5", or "" when verification is disabled.
	Algo string
	// Digest is the lowercase hexadecimal digest.
	Digest string
}

// ResolveChecksum resolves the expected checksum for targetFilename from src.
func ResolveChecksum(ctx context.Context, src SourceConfig, targetFilename, baseDir string, client *http.Client) (ChecksumSpec, string, error) {
	if strings.EqualFold(src.ChecksumType, "none") {
		return ChecksumSpec{}, "source.checksum_type is \"none\"; skipping checksum verification", nil
	}

	if src.Checksum != "" {
		spec, err := parseInlineChecksum(src.Checksum, src.ChecksumType)
		if err != nil {
			return ChecksumSpec{}, "", err
		}
		var warn string
		if src.ChecksumURL != "" {
			warn = "both source.checksum and source.checksum_url set; using source.checksum"
		}
		return spec, warn, nil
	}

	if src.ChecksumURL != "" {
		body, err := readURLOrFile(ctx, src.ChecksumURL, baseDir, src.UserAgent, client)
		if err != nil {
			return ChecksumSpec{}, "", fmt.Errorf("fetch checksum_url %q: %w", src.ChecksumURL, err)
		}
		spec, err := parseChecksumFile(string(body), targetFilename, src.ChecksumType)
		if err != nil {
			return ChecksumSpec{}, "", fmt.Errorf("parse checksum_url %q: %w", src.ChecksumURL, err)
		}
		return spec, "", nil
	}

	return ChecksumSpec{}, "", errors.New("no checksum configured")
}

func parseInlineChecksum(raw, explicitType string) (ChecksumSpec, error) {
	raw = strings.TrimSpace(raw)
	algo := strings.ToLower(strings.TrimSpace(explicitType))
	digest := raw

	if idx := strings.IndexByte(raw, ':'); idx > 0 {
		algo = strings.ToLower(strings.TrimSpace(raw[:idx]))
		digest = strings.TrimSpace(raw[idx+1:])
	}

	digest = strings.ToLower(digest)
	if _, err := hex.DecodeString(digest); err != nil {
		return ChecksumSpec{}, fmt.Errorf("invalid hex checksum %q: %w", raw, err)
	}

	if algo == "" {
		switch len(digest) {
		case 32:
			algo = "md5"
		case 64:
			algo = "sha256"
		case 128:
			algo = "sha512"
		default:
			return ChecksumSpec{}, fmt.Errorf("cannot infer checksum type for %d-char hex digest; specify source.checksum_type", len(digest))
		}
	}

	if err := validateChecksumSpec(algo, digest); err != nil {
		return ChecksumSpec{}, err
	}
	return ChecksumSpec{Algo: algo, Digest: digest}, nil
}

func validateChecksumSpec(algo, digest string) error {
	var wantLen int
	switch algo {
	case "md5":
		wantLen = 32
	case "sha256":
		wantLen = 64
	case "sha512":
		wantLen = 128
	default:
		return fmt.Errorf("unsupported checksum algorithm %q", algo)
	}
	if len(digest) != wantLen {
		return fmt.Errorf("invalid %s digest length %d (expected %d)", algo, len(digest), wantLen)
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return fmt.Errorf("invalid %s hex digest: %w", algo, err)
	}
	return nil
}

// parseChecksumFile parses GNU coreutils ("<hex>  <file>"), BSD ("ALGO (<file>) = <hex>"),
// or single-line bare "<hex>" checksum files.
func parseChecksumFile(content, targetFilename, explicitType string) (ChecksumSpec, error) {
	type entry struct {
		algo   string
		digest string
		name   string
	}

	var entries []entry
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// BSD format: SHA256 (filename) = <hex>
		if eqIdx := strings.LastIndex(line, "="); eqIdx > 0 && strings.Contains(line[:eqIdx], "(") && strings.Contains(line[:eqIdx], ")") {
			left := strings.TrimSpace(line[:eqIdx])
			digest := strings.ToLower(strings.TrimSpace(line[eqIdx+1:]))
			openParen := strings.IndexByte(left, '(')
			closeParen := strings.LastIndexByte(left, ')')
			if openParen > 0 && closeParen > openParen {
				algo := strings.ToLower(strings.TrimSpace(left[:openParen]))
				name := strings.TrimSpace(left[openParen+1 : closeParen])
				if _, err := hex.DecodeString(digest); err == nil {
					entries = append(entries, entry{algo: algo, digest: digest, name: name})
					continue
				}
			}
		}

		fields := strings.Fields(line)
		if len(fields) == 1 {
			if _, err := hex.DecodeString(fields[0]); err == nil {
				entries = append(entries, entry{algo: explicitType, digest: strings.ToLower(fields[0])})
				continue
			}
		}
		if len(fields) >= 2 {
			if _, err := hex.DecodeString(fields[0]); err == nil {
				name := strings.TrimPrefix(fields[1], "*")
				entries = append(entries, entry{algo: explicitType, digest: strings.ToLower(fields[0]), name: name})
				continue
			}
		}
	}

	if len(entries) == 0 {
		return ChecksumSpec{}, errors.New("no valid checksum entries found")
	}

	chosen := entries[0]
	if targetFilename != "" {
		baseTarget := filepath.Base(targetFilename)
		matched := false
		for _, e := range entries {
			if e.name == targetFilename || filepath.Base(e.name) == baseTarget {
				chosen = e
				matched = true
				break
			}
		}
		if !matched && len(entries) > 1 {
			return ChecksumSpec{}, fmt.Errorf("checksum for %q not found in checksum file", baseTarget)
		}
	}

	return parseInlineChecksum(chosen.digest, chosen.algo)
}

func newHasher(algo string) (hash.Hash, error) {
	switch algo {
	case "md5":
		return md5.New(), nil
	case "sha256":
		return sha256.New(), nil
	case "sha512":
		return sha512.New(), nil
	default:
		return nil, fmt.Errorf("unsupported checksum algorithm %q", algo)
	}
}

// HashFile computes the hex digest of path using algo ("sha256", "sha512", or "md5").
func HashFile(path, algo string) (string, error) {
	return HashFileContext(context.Background(), path, algo)
}

// HashFileContext computes the hex digest of path using algo ("sha256", "sha512", or "md5"),
// aborting promptly if ctx is cancelled.
func HashFileContext(ctx context.Context, path, algo string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	h, err := newHasher(algo)
	if err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := io.Copy(h, fsutil.ContextReader(ctx, f)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func readURLOrFile(ctx context.Context, raw, baseDir, userAgent string, client *http.Client) ([]byte, error) {
	if isHTTPURL(raw) {
		if client == nil {
			client = http.DefaultClient
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if err != nil {
			return nil, err
		}
		if userAgent != "" {
			req.Header.Set("User-Agent", userAgent)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, raw)
		}
		return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	}

	localPath, err := resolveLocalSourcePath(raw, baseDir)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(localPath)
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

func resolveLocalSourcePath(raw, baseDir string) (string, error) {
	if strings.HasPrefix(raw, "file://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", err
		}
		return u.Path, nil
	}
	return ResolvePath(baseDir, raw), nil
}

func sourceFilename(raw string) string {
	if isHTTPURL(raw) {
		u, err := url.Parse(raw)
		if err == nil && u.Path != "" {
			return path.Base(u.Path)
		}
	}
	return filepath.Base(raw)
}

// FetchSource retrieves the first reachable URL or local file from src,
// verifies its checksum, and returns the local filesystem path.
func FetchSource(ctx context.Context, src SourceConfig, baseDir string, opts DownloadOptions) (string, error) {
	if len(src.URLs) == 0 {
		return "", errors.New("source.urls is empty")
	}

	client := opts.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}

	cacheDir := opts.CacheDir
	if cacheDir == "" {
		var err error
		cacheDir, err = ResolveCacheDir("")
		if err != nil {
			return "", err
		}
	}
	imagesCacheDir := filepath.Join(cacheDir, "images")

	var errs []error
	for _, raw := range src.URLs {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}

		filename := sourceFilename(raw)
		spec, warn, err := ResolveChecksum(ctx, src, filename, baseDir, client)
		if warn != "" {
			logf(opts.Log, "warning: %s\n", warn)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", raw, err))
			continue
		}

		if !isHTTPURL(raw) {
			localPath, err := resolveLocalSourcePath(raw, baseDir)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", raw, err))
				continue
			}
			if _, err := os.Stat(localPath); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", localPath, err))
				continue
			}
			if spec.Algo != "" {
				got, err := HashFileContext(ctx, localPath, spec.Algo)
				if err != nil {
					if ctx.Err() != nil {
						return "", ctx.Err()
					}
					errs = append(errs, fmt.Errorf("%s: %w", localPath, err))
					continue
				}
				if got != spec.Digest {
					errs = append(errs, fmt.Errorf("%s: %s checksum mismatch (got %s, want %s)", localPath, spec.Algo, got, spec.Digest))
					continue
				}
			}
			logf(opts.Log, "Using local source image: %s\n", localPath)
			return localPath, nil
		}

		dst, err := downloadCachedHTTP(ctx, raw, filename, spec, src.UserAgent, imagesCacheDir, client, opts.Log)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", raw, err))
			continue
		}
		return dst, nil
	}

	return "", fmt.Errorf("failed to fetch source image: %w", errors.Join(errs...))
}

func cacheKey(rawURL string, spec ChecksumSpec, filename string) string {
	sum := sha256.Sum256([]byte(rawURL + "|" + spec.Algo + ":" + spec.Digest))
	prefix := hex.EncodeToString(sum[:8])
	safeName := filepath.Base(filename)
	if safeName == "" || safeName == "." || safeName == "/" {
		safeName = "image"
	}
	return prefix + "-" + safeName
}

func downloadCachedHTTP(ctx context.Context, rawURL, filename string, spec ChecksumSpec, userAgent, cacheDir string, client *http.Client, log io.Writer) (string, error) {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", fmt.Errorf("create image cache dir: %w", err)
	}

	targetPath := filepath.Join(cacheDir, cacheKey(rawURL, spec, filename))

	if _, err := os.Stat(targetPath); err == nil {
		if spec.Algo == "" {
			logf(log, "Using cached image: %s\n", targetPath)
			return targetPath, nil
		}
		got, err := HashFileContext(ctx, targetPath, spec.Algo)
		if err == nil && got == spec.Digest {
			logf(log, "Using verified cached image: %s\n", targetPath)
			return targetPath, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		logf(log, "Cached image checksum mismatch; removing %s and re-downloading\n", targetPath)
		_ = os.Remove(targetPath)
	}

	logf(log, "Downloading %s\n", rawURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d downloading %s", resp.StatusCode, rawURL)
	}

	tmpFile, err := os.CreateTemp(cacheDir, ".download-*.part")
	if err != nil {
		return "", fmt.Errorf("create temp download file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	var w io.Writer = tmpFile
	var h hash.Hash
	if spec.Algo != "" {
		h, err = newHasher(spec.Algo)
		if err != nil {
			_ = tmpFile.Close()
			return "", err
		}
		w = io.MultiWriter(tmpFile, h)
	}

	if _, err := io.Copy(w, resp.Body); err != nil {
		_ = tmpFile.Close()
		return "", fmt.Errorf("download %s: %w", rawURL, err)
	}
	if err := tmpFile.Close(); err != nil {
		return "", err
	}

	if h != nil {
		got := hex.EncodeToString(h.Sum(nil))
		if got != spec.Digest {
			return "", fmt.Errorf("%s checksum mismatch for %s (got %s, want %s)", spec.Algo, rawURL, got, spec.Digest)
		}
	}

	if err := os.Rename(tmpPath, targetPath); err != nil {
		return "", fmt.Errorf("commit cached image: %w", err)
	}
	cleanupTmp = false
	logf(log, "Saved image to cache: %s\n", targetPath)
	return targetPath, nil
}
