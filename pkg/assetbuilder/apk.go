package assetbuilder

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// DefaultAlpineMirror is the base URL for Alpine Linux package repositories.
const DefaultAlpineMirror = "https://dl-cdn.alpinelinux.org/alpine"

// DefaultAlpineVersion is the pinned Alpine Linux release branch used to assemble microVM assets.
const DefaultAlpineVersion = "v3.25"

// APKPackage holds metadata parsed from an Alpine APKINDEX entry.
type APKPackage struct {
	Name     string
	Version  string
	Arch     string
	Repo     string // "main" or "community"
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
	for i := 0; i < len(token); i++ {
		switch token[i] {
		case '=', '<', '>', '~':
			return token[:i]
		}
	}
	return token
}

// FetchAPKIndex downloads and parses APKINDEX.tar.gz for the requested Alpine repositories.
// When cacheDir is non-empty and a cached APKINDEX.tar.gz exists, it is reused without network access.
func FetchAPKIndex(ctx context.Context, client *http.Client, mirror, version, alpineArch string, repos []string, cacheDir string) (*APKIndex, error) {
	if client == nil {
		client = http.DefaultClient
	}
	idx := &APKIndex{}
	for _, repo := range repos {
		var data []byte
		var cached string
		if cacheDir != "" {
			cached = filepath.Join(cacheDir, version, alpineArch, repo, "APKINDEX.tar.gz")
			if b, err := os.ReadFile(cached); err == nil && len(b) > 0 {
				data = b
			}
		}
		if len(data) == 0 {
			url := fmt.Sprintf("%s/%s/%s/%s/APKINDEX.tar.gz", strings.TrimRight(mirror, "/"), version, repo, alpineArch)
			var err error
			data, err = httpGetBytes(ctx, client, url)
			if err != nil {
				return nil, fmt.Errorf("fetch %s: %w", url, err)
			}
			if cached != "" {
				if err := os.MkdirAll(filepath.Dir(cached), 0o755); err == nil {
					_ = os.WriteFile(cached, data, 0o644)
				}
			}
		}
		indexText, err := extractFileFromTarGZ(data, "APKINDEX")
		if err != nil {
			return nil, fmt.Errorf("read APKINDEX (%s): %w", repo, err)
		}
		ParseAPKIndex(string(indexText), repo, idx)
	}
	return idx, nil
}

// DownloadAPK downloads an .apk package, caching it under cacheDir if non-empty.
func DownloadAPK(ctx context.Context, client *http.Client, mirror, version, alpineArch string, pkg APKPackage, cacheDir string) ([]byte, error) {
	if client == nil {
		client = http.DefaultClient
	}
	if cacheDir != "" {
		cached := filepath.Join(cacheDir, version, alpineArch, pkg.Repo, pkg.Filename())
		if data, err := os.ReadFile(cached); err == nil && len(data) > 0 {
			return data, nil
		}
	}

	url := fmt.Sprintf("%s/%s/%s/%s/%s", strings.TrimRight(mirror, "/"), version, pkg.Repo, alpineArch, pkg.Filename())
	data, err := httpGetBytes(ctx, client, url)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}

	if cacheDir != "" {
		cached := filepath.Join(cacheDir, version, alpineArch, pkg.Repo, pkg.Filename())
		if err := os.MkdirAll(filepath.Dir(cached), 0o755); err == nil {
			_ = os.WriteFile(cached, data, 0o644)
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
