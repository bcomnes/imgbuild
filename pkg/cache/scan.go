package cache

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func scanCategory(catDir string, cat Category) ([]Entry, error) {
	dirInfo, err := os.Lstat(catDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if !dirInfo.IsDir() {
		return nil, nil
	}

	if cat == CategoryAPK {
		return scanAPKCategory(catDir)
	}

	dirEntries, err := os.ReadDir(catDir)
	if err != nil {
		return nil, err
	}

	entries := make([]Entry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		fullPath := filepath.Join(catDir, name)
		e, err := buildTopLevelEntry(cat, name, fullPath)
		if err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, nil
}

func buildTopLevelEntry(cat Category, name, fullPath string) (Entry, error) {
	info, err := os.Lstat(fullPath)
	if err != nil {
		return Entry{}, err
	}

	e := Entry{
		Category: cat,
		Name:     name,
		Path:     fullPath,
		ModTime:  info.ModTime().UTC(),
	}

	switch {
	case info.Mode()&os.ModeSymlink != 0:
		e.Kind = KindSymlink
	case info.IsDir():
		e.Kind = KindDir
		size, count, latest, err := walkDirStats(fullPath)
		if err != nil {
			return Entry{}, err
		}
		e.SizeBytes = size
		e.FileCount = count
		if latest.After(e.ModTime) {
			e.ModTime = latest
		}
	default:
		e.Kind = KindFile
		e.SizeBytes = info.Size()
		e.FileCount = 1
	}

	annotateEntryMetadata(&e)
	return e, nil
}

func annotateEntryMetadata(e *Entry) {
	name := e.Name
	switch e.Category {
	case CategoryImages:
		if strings.HasPrefix(name, ".imgbuild-tmp-") {
			e.Temporary = true
			return
		}
		if key, rest, ok := splitHex16Prefix(name, "-"); ok && rest != "" {
			e.Key = key
			e.Filename = rest
		} else {
			e.Filename = name
		}
	case CategoryVM:
		if strings.HasPrefix(name, ".vm-auto-") || strings.HasPrefix(name, ".imgbuild-tmp-") {
			e.Temporary = true
			return
		}
		if strings.HasPrefix(name, "auto-") {
			if arch, key, ok := splitArchHex16(strings.TrimPrefix(name, "auto-")); ok {
				e.Arch = arch
				e.Key = key
			}
		} else if isHex16(name) {
			e.Key = name
		}
	case CategoryQemu:
		if strings.HasPrefix(name, ".imgbuild-tmp-") {
			e.Temporary = true
			return
		}
		if isHex16(name) {
			e.Key = name
		}
		if e.Kind == KindDir {
			if children, err := os.ReadDir(e.Path); err == nil {
				for _, ch := range children {
					switch ch.Name() {
					case "qemu-aarch64-static":
						e.Filename = ch.Name()
						e.Arch = "arm64"
					case "qemu-arm-static":
						e.Filename = ch.Name()
						e.Arch = "arm"
					case "qemu-x86_64-static":
						e.Filename = ch.Name()
						e.Arch = "amd64"
					}
				}
			}
		}
	case CategoryQemuSystem:
		if strings.HasPrefix(name, ".unpack-") || strings.HasPrefix(name, ".qemu-sys-auto-") || strings.HasPrefix(name, ".imgbuild-tmp-") {
			e.Temporary = true
			return
		}
		if strings.HasPrefix(name, "auto-archive-") {
			if arch, key, ok := splitArchHex16(strings.TrimPrefix(name, "auto-archive-")); ok {
				e.Arch = arch
				e.Key = key
			}
		} else if arch, key, ok := splitArchHex16(name); ok {
			e.Arch = arch
			e.Key = key
			if e.Kind == KindDir {
				_, err := os.Lstat(filepath.Join(e.Path, ".ready"))
				ready := err == nil
				e.Ready = &ready
			}
		}
	}
}

func scanAPKCategory(catDir string) ([]Entry, error) {
	type rawFile struct {
		rel     string
		path    string
		kind    EntryKind
		size    int64
		modTime time.Time
	}

	var files []rawFile
	byRel := make(map[string]int)

	err := filepath.WalkDir(catDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == catDir || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(catDir, p)
		if err != nil {
			return err
		}
		slashRel := filepath.ToSlash(rel)
		rf := rawFile{
			rel:     slashRel,
			path:    p,
			modTime: info.ModTime().UTC(),
		}
		if info.Mode()&os.ModeSymlink != 0 {
			rf.kind = KindSymlink
		} else {
			rf.kind = KindFile
			rf.size = info.Size()
		}
		byRel[slashRel] = len(files)
		files = append(files, rf)
		return nil
	})
	if err != nil {
		return nil, err
	}

	folded := make(map[string]bool)
	for _, rf := range files {
		if strings.HasSuffix(rf.rel, "/APKINDEX.tar.gz.meta.json") || rf.rel == "APKINDEX.tar.gz.meta.json" {
			sibling := strings.TrimSuffix(rf.rel, ".meta.json")
			if _, hasSibling := byRel[sibling]; hasSibling {
				folded[rf.rel] = true
			}
		}
	}

	entries := make([]Entry, 0, len(files)-len(folded))
	for _, rf := range files {
		if folded[rf.rel] {
			continue
		}
		e := Entry{
			Category: CategoryAPK,
			Name:     rf.rel,
			Path:     rf.path,
			Kind:     rf.kind,
			ModTime:  rf.modTime,
			Filename: filepath.Base(rf.rel),
		}
		if rf.kind == KindFile {
			e.SizeBytes = rf.size
			e.FileCount = 1
		}
		if strings.HasPrefix(e.Filename, ".imgbuild-tmp-") {
			e.Temporary = true
		}

		// Standard apk-cache layout: <version>/<alpineArch>/<repo>/<file>.
		if parts := strings.Split(rf.rel, "/"); len(parts) == 4 {
			e.Arch = parts[1]
		}

		metaRel := rf.rel + ".meta.json"
		if metaIdx, ok := byRel[metaRel]; ok && folded[metaRel] {
			meta := files[metaIdx]
			if meta.kind == KindFile {
				e.SizeBytes += meta.size
				e.FileCount++
			}
			if meta.modTime.After(e.ModTime) {
				e.ModTime = meta.modTime
			}
			info := &APKIndexInfo{}
			if data, err := os.ReadFile(meta.path); err == nil {
				_ = json.Unmarshal(data, info)
			}
			e.APKIndex = info
		}

		entries = append(entries, e)
	}

	return entries, nil
}

func walkDirStats(root string) (sizeBytes int64, fileCount int, latest time.Time, err error) {
	err = filepath.WalkDir(root, func(_ string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		mt := info.ModTime().UTC()
		if mt.After(latest) {
			latest = mt
		}
		if d.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		sizeBytes += info.Size()
		fileCount++
		return nil
	})
	return sizeBytes, fileCount, latest, err
}

func collectRelativeFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == root || d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(files)
	return files, nil
}

func isHex16(s string) bool {
	if len(s) != 16 {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
			return false
		}
	}
	return true
}

func splitHex16Prefix(s, sep string) (key, rest string, ok bool) {
	if len(s) <= 16+len(sep) || !strings.HasPrefix(s[16:], sep) {
		return "", "", false
	}
	prefix := s[:16]
	if !isHex16(prefix) {
		return "", "", false
	}
	return prefix, s[16+len(sep):], true
}

func splitArchHex16(s string) (arch, key string, ok bool) {
	idx := strings.LastIndexByte(s, '-')
	if idx <= 0 {
		return "", "", false
	}
	candidateKey := s[idx+1:]
	if !isHex16(candidateKey) {
		return "", "", false
	}
	return s[:idx], candidateKey, true
}
