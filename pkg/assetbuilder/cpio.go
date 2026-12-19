package assetbuilder

import (
	"bytes"
	"fmt"
	"io"
	"sort"
	"strings"
)

const (
	// Unix file type bits for SVR4 newc CPIO headers.
	modeTypeMask = 0o170000
	modeDir      = 0o040000
	modeReg      = 0o100000
	modeSymlink  = 0o120000
)

// CPIOEntry describes a single filesystem entry in a newc CPIO archive.
type CPIOEntry struct {
	// Name is the path inside the archive without a leading slash (e.g. "usr/bin/parted").
	Name string
	// Mode contains both the Unix file type bits and permission bits.
	Mode uint32
	// Data holds file contents for regular files, or the link target for symlinks.
	Data []byte
}

// CPIOBuilder collects entries in a deterministic deduplicated map and encodes them
// into an SVR4 newc (070701) CPIO archive suitable for a Linux kernel initramfs.
type CPIOBuilder struct {
	entries map[string]CPIOEntry
}

// NewCPIOBuilder returns an empty CPIOBuilder.
func NewCPIOBuilder() *CPIOBuilder {
	return &CPIOBuilder{
		entries: make(map[string]CPIOEntry),
	}
}

// AddDir adds a directory entry (and all missing parent directories).
func (b *CPIOBuilder) AddDir(name string, perm uint32) {
	name = cleanCPIOName(name)
	if name == "" || name == "." {
		return
	}
	b.ensureParents(name)
	b.entries[name] = CPIOEntry{
		Name: name,
		Mode: modeDir | (perm & 0o7777),
	}
}

// AddFile adds a regular file entry (creating missing parent directories automatically).
func (b *CPIOBuilder) AddFile(name string, perm uint32, data []byte) {
	name = cleanCPIOName(name)
	if name == "" || name == "." {
		return
	}
	b.ensureParents(name)
	copied := make([]byte, len(data))
	copy(copied, data)
	b.entries[name] = CPIOEntry{
		Name: name,
		Mode: modeReg | (perm & 0o7777),
		Data: copied,
	}
}

// AddSymlink adds a symbolic link entry pointing to target.
func (b *CPIOBuilder) AddSymlink(name, target string) {
	name = cleanCPIOName(name)
	if name == "" || name == "." {
		return
	}
	b.ensureParents(name)
	b.entries[name] = CPIOEntry{
		Name: name,
		Mode: modeSymlink | 0o777,
		Data: []byte(target),
	}
}

// Has reports whether an entry with name already exists in the builder.
func (b *CPIOBuilder) Has(name string) bool {
	_, ok := b.entries[cleanCPIOName(name)]
	return ok
}

func (b *CPIOBuilder) ensureParents(name string) {
	parts := strings.Split(name, "/")
	for i := 1; i < len(parts); i++ {
		parent := strings.Join(parts[:i], "/")
		if _, exists := b.entries[parent]; !exists {
			b.entries[parent] = CPIOEntry{
				Name: parent,
				Mode: modeDir | 0o755,
			}
		}
	}
}

func cleanCPIOName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimPrefix(name, "./")
	name = strings.TrimPrefix(name, "/")
	name = strings.TrimSuffix(name, "/")
	return name
}

// WriteTo serializes all entries in deterministic lexicographical order followed by TRAILER!!!.
func (b *CPIOBuilder) WriteTo(w io.Writer) (int64, error) {
	names := make([]string, 0, len(b.entries))
	for name := range b.entries {
		names = append(names, name)
	}
	sort.Strings(names)

	var total int64
	var ino uint32 = 1
	for _, name := range names {
		e := b.entries[name]
		nlink := uint32(1)
		if e.Mode&modeTypeMask == modeDir {
			nlink = 2
		}
		n, err := writeCPIOEntry(w, ino, e.Mode, nlink, e.Name, e.Data)
		total += n
		if err != nil {
			return total, err
		}
		ino++
	}

	n, err := writeCPIOEntry(w, 0, 0, 1, "TRAILER!!!", nil)
	total += n
	return total, err
}

func writeCPIOEntry(w io.Writer, ino, mode, nlink uint32, name string, data []byte) (int64, error) {
	nameBytes := append([]byte(name), 0)
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "070701%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X",
		ino,
		mode,
		uint32(0), // uid
		uint32(0), // gid
		nlink,
		uint32(0), // mtime (0 for reproducibility)
		uint32(len(data)),
		uint32(0), // devmajor
		uint32(0), // devminor
		uint32(0), // rdevmajor
		uint32(0), // rdevminor
		uint32(len(nameBytes)),
		uint32(0), // check
	)
	buf.Write(nameBytes)
	writePad4(&buf)

	var total int64
	n, err := w.Write(buf.Bytes())
	total += int64(n)
	if err != nil {
		return total, err
	}

	if len(data) > 0 {
		n, err = w.Write(data)
		total += int64(n)
		if err != nil {
			return total, err
		}
		if pad := pad4Len(len(data)); pad > 0 {
			zeros := [4]byte{}
			n, err = w.Write(zeros[:pad])
			total += int64(n)
			if err != nil {
				return total, err
			}
		}
	}

	return total, nil
}

func pad4Len(n int) int {
	rem := n % 4
	if rem == 0 {
		return 0
	}
	return 4 - rem
}

func writePad4(buf *bytes.Buffer) {
	if pad := pad4Len(buf.Len()); pad > 0 {
		zeros := [4]byte{}
		buf.Write(zeros[:pad])
	}
}
