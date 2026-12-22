package imgbuild

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config describes an image customization job.
type Config struct {
	// Vars defines default template variables referenced as ${name}.
	Vars map[string]string `json:"vars,omitempty"`
	// Source configures the base disk image download and extraction.
	Source SourceConfig `json:"source"`
	// Image configures the target disk image path, optional resize, and partition mounts.
	Image ImageConfig `json:"image"`
	// Chroot configures virtual filesystem mounts and chroot environment settings.
	Chroot ChrootConfig `json:"chroot,omitempty"`
	// Qemu configures optional cross-architecture emulation overrides.
	Qemu QemuConfig `json:"qemu,omitempty"`
	// HostSetup specifies optional commands executed on the host/VM before entering chroot.
	// Elements may reference $MOUNTPOINT and $IMAGE_PATH.
	HostSetup [][]string `json:"host_setup,omitempty"`
	// Provision lists ordered file-copy and chroot shell customization steps.
	Provision []ProvisionStep `json:"provision,omitempty"`
	// Output configures optional post-unmount compression and checksum generation.
	Output OutputConfig `json:"output,omitempty"`

	// BaseDir is the directory containing the config file used to resolve relative paths.
	BaseDir string `json:"-"`
}

// SourceConfig describes the upstream or local base disk image.
type SourceConfig struct {
	// URLs lists one or more http(s) URLs or local file paths to try in order.
	URLs []string `json:"urls"`
	// Checksum provides an inline checksum such as "sha256:<hex>" or "<hex>" (with ChecksumType).
	Checksum string `json:"checksum,omitempty"`
	// ChecksumURL points to a remote or local checksum file (e.g. "<url>.sha256").
	ChecksumURL string `json:"checksum_url,omitempty"`
	// ChecksumType specifies the hash algorithm ("sha256", "sha512", "md5") or "none".
	ChecksumType string `json:"checksum_type,omitempty"`
	// UserAgent overrides the HTTP User-Agent header when downloading URLs.
	UserAgent string `json:"user_agent,omitempty"`
	// UnarchiveCmd overrides archive extraction. Elements may reference $ARCHIVE_PATH and $TMP_DIR.
	UnarchiveCmd []string `json:"unarchive_cmd,omitempty"`
}

// ImageConfig describes the target disk image and its partitions.
type ImageConfig struct {
	// Method selects the image preparation strategy: "existing" (default, customize a
	// downloaded .img/.raw/.qcow2 disk image) or "new" (create/partition/format a fresh
	// image and populate it from a rootfs tarball such as Arch Linux ARM).
	Method string `json:"method,omitempty"`
	// Path is the destination path for the customized raw image file.
	Path string `json:"path"`
	// Size sets the raw image size (required for method="new"; optional resize target for method="existing").
	Size string `json:"size,omitempty"`
	// SizeBytes is the parsed byte size from Size.
	SizeBytes uint64 `json:"-"`
	// PartitionTable sets the partition table type for method="new": "dos" (default) or "gpt".
	PartitionTable string `json:"partition_table,omitempty"`
	// MountPath overrides the temporary root mount directory used during provisioning.
	MountPath string `json:"mount_path,omitempty"`
	// Partitions lists image partitions to mount (and create/format for method="new", or expand for method="existing").
	Partitions []Partition `json:"partitions"`
}

// Partition describes a partition on the disk image.
type Partition struct {
	// Index is the 1-based partition number on the disk image.
	Index int `json:"index"`
	// Name is an optional descriptive label (used as GPT partition name for method="new").
	Name string `json:"name,omitempty"`
	// Type sets the partition type for method="new" (e.g. "b", "83" for dos; "EF00", "8300" for gpt).
	Type string `json:"type,omitempty"`
	// StartSector optionally sets the starting sector for method="new".
	StartSector int `json:"start_sector,omitempty"`
	// Size sets the partition size for method="new" (e.g. "256M", or "0" for remaining space).
	Size string `json:"size,omitempty"`
	// Filesystem sets the filesystem to format with mkfs.<filesystem> for method="new" (e.g. "vfat", "ext4").
	Filesystem string `json:"filesystem,omitempty"`
	// FilesystemOptions specifies extra flags passed to mkfs.<filesystem> for method="new".
	FilesystemOptions []string `json:"filesystem_options,omitempty"`
	// Mountpoint is the mount path inside the chroot (e.g. "/" or "/boot/firmware").
	Mountpoint string `json:"mountpoint,omitempty"`
	// Expand marks this partition to be expanded to fill grown image space (method="existing").
	Expand bool `json:"expand,omitempty"`
	// MountOptions specifies optional mount -o options for this partition.
	MountOptions []string `json:"mount_options,omitempty"`
}

// ChrootConfig configures chroot virtual filesystem mounts and environment.
type ChrootConfig struct {
	// Mounts overrides the default virtual filesystem mounts (/proc, /sys, /dev, /dev/pts, binfmt_misc).
	Mounts []ChrootMount `json:"mounts,omitempty"`
	// AdditionalMounts appends extra mounts to the active chroot mount list.
	AdditionalMounts []ChrootMount `json:"additional_mounts,omitempty"`
	// Env specifies additional KEY=VALUE environment entries passed inside chroot.
	Env []string `json:"env,omitempty"`
	// ResolvConf, when true, temporarily makes host/VM DNS resolution available inside the chroot.
	ResolvConf bool `json:"resolv_conf,omitempty"`
}

// ChrootMount describes a virtual or bind mount inside the chroot.
type ChrootMount struct {
	// Type is the mount type ("proc", "sysfs", "devpts", "binfmt_misc", "bind", or "rbind").
	Type string `json:"type"`
	// Source is the mount source path or pseudo-filesystem name.
	Source string `json:"source"`
	// Destination is the target mountpoint inside the chroot (e.g. "/proc").
	Destination string `json:"destination"`
}

// QemuConfig configures cross-architecture emulation overrides.
type QemuConfig struct {
	// Binary explicitly specifies a host qemu-*-static binary path.
	Binary string `json:"binary,omitempty"`
	// Destination overrides where the QEMU binary is copied inside the chroot when needed.
	Destination string `json:"destination,omitempty"`
	// Disabled skips QEMU/binfmt_misc setup completely.
	Disabled bool `json:"disabled,omitempty"`
}

// ProvisionStep describes a single customization action.
type ProvisionStep struct {
	// Type must be "file" or "shell".
	Type string `json:"type"`
	// Source is the local file or directory path for "file" steps.
	Source string `json:"source,omitempty"`
	// Destination is the target path inside the image rootfs for "file" steps.
	Destination string `json:"destination,omitempty"`
	// Mode optionally sets the octal file permissions (e.g. "0755") for copied files.
	Mode string `json:"mode,omitempty"`
	// Script is the local script file path for "shell" steps.
	Script string `json:"script,omitempty"`
	// Inline is a list of shell commands executed in order for "shell" steps.
	Inline []string `json:"inline,omitempty"`
	// Env specifies environment variables passed to "shell" steps.
	Env map[string]string `json:"env,omitempty"`
}

// OutputConfig controls optional post-unmount compression and checksum generation.
type OutputConfig struct {
	// Compress selects post-unmount compression: "", "gz", "xz", "zst", or "tar.gz".
	Compress string `json:"compress,omitempty"`
	// Checksum selects an optional checksum file to generate: "", "sha256", or "md5".
	Checksum string `json:"checksum,omitempty"`
	// KeepRaw keeps the uncompressed .img file when Compress is set. Defaults to false.
	KeepRaw bool `json:"keep_raw,omitempty"`
}

// LoadOptions configures how LoadConfig merges variable overrides.
type LoadOptions struct {
	// VarFiles lists JSON files containing flat string key-value variable overrides.
	VarFiles []string
	// Vars defines highest-precedence variable overrides (e.g. from -var CLI flags).
	Vars map[string]string
	// CheckSchema validates the source JSON against the embedded v1 schema before expansion.
	CheckSchema bool
}

// DefaultChrootMounts returns the default Linux virtual filesystem mounts used for chroot.
func DefaultChrootMounts() []ChrootMount {
	return []ChrootMount{
		{Type: "proc", Source: "proc", Destination: "/proc"},
		{Type: "sysfs", Source: "sysfs", Destination: "/sys"},
		{Type: "bind", Source: "/dev", Destination: "/dev"},
		{Type: "devpts", Source: "devpts", Destination: "/dev/pts"},
		{Type: "binfmt_misc", Source: "binfmt_misc", Destination: "/proc/sys/fs/binfmt_misc"},
	}
}

// LoadConfig reads a JSON config file, optionally checks its schema, applies
// variable overrides, expands ${var} placeholders, normalizes defaults, and validates the result.
func LoadConfig(path string, opts LoadOptions) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}

	if opts.CheckSchema {
		if err := checkConfigSchema(data); err != nil {
			return nil, fmt.Errorf("check config %q against v1 schema: %w", path, err)
		}
	}

	var document struct {
		Config
		Schema string `json:"$schema"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&document); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", path, err)
	}
	cfg := document.Config

	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve config path %q: %w", path, err)
	}
	cfg.BaseDir = filepath.Dir(absPath)

	vars := make(map[string]string, len(cfg.Vars))
	maps.Copy(vars, cfg.Vars)

	for _, vf := range opts.VarFiles {
		vfData, err := os.ReadFile(vf)
		if err != nil {
			return nil, fmt.Errorf("read var-file %q: %w", vf, err)
		}
		var overrides map[string]string
		if err := json.Unmarshal(vfData, &overrides); err != nil {
			return nil, fmt.Errorf("parse var-file %q: %w", vf, err)
		}
		maps.Copy(vars, overrides)
	}

	maps.Copy(vars, opts.Vars)
	cfg.Vars = vars

	if err := expandConfig(&cfg, vars); err != nil {
		return nil, err
	}

	if err := normalizeConfig(&cfg); err != nil {
		return nil, err
	}

	if err := Validate(&cfg); err != nil {
		return nil, err
	}

	return &cfg, nil
}

func normalizeConfig(cfg *Config) error {
	cfg.Source.ChecksumType = strings.ToLower(strings.TrimSpace(cfg.Source.ChecksumType))
	cfg.Image.Method = strings.ToLower(strings.TrimSpace(cfg.Image.Method))
	cfg.Image.PartitionTable = strings.ToLower(strings.TrimSpace(cfg.Image.PartitionTable))
	cfg.Output.Compress = strings.ToLower(strings.TrimSpace(cfg.Output.Compress))
	cfg.Output.Checksum = strings.ToLower(strings.TrimSpace(cfg.Output.Checksum))

	if cfg.Image.Method == "new" && cfg.Image.PartitionTable == "" {
		cfg.Image.PartitionTable = "dos"
	}

	if cfg.Image.Size != "" {
		n, err := ParseSize(cfg.Image.Size)
		if err != nil {
			return fmt.Errorf("invalid image.size %q: %w", cfg.Image.Size, err)
		}
		cfg.Image.SizeBytes = n
	}

	if len(cfg.Chroot.Mounts) == 0 {
		cfg.Chroot.Mounts = DefaultChrootMounts()
	}
	if len(cfg.Chroot.AdditionalMounts) > 0 {
		cfg.Chroot.Mounts = append(cfg.Chroot.Mounts, cfg.Chroot.AdditionalMounts...)
		cfg.Chroot.AdditionalMounts = nil
	}

	if cfg.Qemu.Binary != "" && cfg.Qemu.Destination == "" {
		cfg.Qemu.Destination = cfg.Qemu.Binary
	}

	return nil
}

// Validate checks cfg for structural and semantic errors without modifying disk.
func Validate(cfg *Config) error {
	if cfg == nil {
		return errors.New("config is nil")
	}

	var errs []error

	if len(cfg.Source.URLs) == 0 {
		errs = append(errs, errors.New("source.urls must contain at least one URL or file path"))
	} else {
		for i, u := range cfg.Source.URLs {
			if strings.TrimSpace(u) == "" {
				errs = append(errs, fmt.Errorf("source.urls[%d] must not be empty", i))
			}
		}
	}

	switch cfg.Source.ChecksumType {
	case "", "md5", "sha256", "sha512", "none":
	default:
		errs = append(errs, fmt.Errorf("unsupported source.checksum_type %q (supported: sha256, sha512, md5, none)", cfg.Source.ChecksumType))
	}

	if cfg.Source.ChecksumType != "none" && cfg.Source.Checksum == "" && cfg.Source.ChecksumURL == "" {
		errs = append(errs, errors.New("source.checksum or source.checksum_url must be set (or set source.checksum_type to \"none\")"))
	}

	if strings.TrimSpace(cfg.Image.Path) == "" {
		errs = append(errs, errors.New("image.path must be set"))
	}

	switch cfg.Image.Method {
	case "", "existing", "new":
	default:
		errs = append(errs, fmt.Errorf("unsupported image.method %q (supported: existing, new)", cfg.Image.Method))
	}

	if cfg.Image.Method == "new" {
		if cfg.Image.Size == "" {
			errs = append(errs, errors.New("image.size must be set when image.method is \"new\""))
		}
		switch cfg.Image.PartitionTable {
		case "", "dos", "gpt":
		default:
			errs = append(errs, fmt.Errorf("unsupported image.partition_table %q (supported: dos, gpt)", cfg.Image.PartitionTable))
		}
	}

	if cfg.Image.Size != "" {
		if cfg.Image.SizeBytes == 0 {
			n, err := ParseSize(cfg.Image.Size)
			if err != nil {
				errs = append(errs, fmt.Errorf("invalid image.size %q: %w", cfg.Image.Size, err))
			} else {
				cfg.Image.SizeBytes = n
			}
		}
		if cfg.Image.SizeBytes == 0 {
			errs = append(errs, errors.New("image.size must be greater than zero"))
		}
	}

	if len(cfg.Image.Partitions) == 0 {
		errs = append(errs, errors.New("image.partitions must specify at least one partition"))
	}

	seenIndex := make(map[int]bool, len(cfg.Image.Partitions))
	seenMount := make(map[string]bool, len(cfg.Image.Partitions))
	hasRoot := false
	expandCount := 0
	for i, p := range cfg.Image.Partitions {
		if p.Index < 1 {
			errs = append(errs, fmt.Errorf("image.partitions[%d].index must be >= 1", i))
		} else if seenIndex[p.Index] {
			errs = append(errs, fmt.Errorf("duplicate partition index %d", p.Index))
		} else {
			seenIndex[p.Index] = true
		}

		if p.Mountpoint != "" {
			if !strings.HasPrefix(p.Mountpoint, "/") {
				errs = append(errs, fmt.Errorf("image.partitions[%d].mountpoint %q must start with '/'", i, p.Mountpoint))
			}
			clean := filepath.Clean(p.Mountpoint)
			if seenMount[clean] {
				errs = append(errs, fmt.Errorf("duplicate partition mountpoint %q", clean))
			}
			seenMount[clean] = true
			if clean == "/" {
				hasRoot = true
			}
		}

		if p.Expand {
			if cfg.Image.Method == "new" {
				errs = append(errs, fmt.Errorf("image.partitions[%d].expand is only valid for existing images", i))
			}
			expandCount++
		}
		if cfg.Image.Method == "new" {
			if strings.TrimSpace(p.Type) == "" {
				errs = append(errs, fmt.Errorf("image.partitions[%d].type must be set when image.method is \"new\"", i))
			}
			if strings.TrimSpace(p.Filesystem) == "" {
				errs = append(errs, fmt.Errorf("image.partitions[%d].filesystem must be set when image.method is \"new\"", i))
			}
		}
	}

	if len(cfg.Image.Partitions) > 0 && !hasRoot {
		errs = append(errs, errors.New("image.partitions must include a partition mounted at \"/\""))
	}
	if expandCount > 1 {
		errs = append(errs, fmt.Errorf("at most one partition may set expand=true (found %d)", expandCount))
	}
	if expandCount == 1 && cfg.Image.Size == "" {
		errs = append(errs, errors.New("image.size must be set when a partition has expand=true"))
	}

	for i, step := range cfg.Provision {
		switch step.Type {
		case "file":
			if step.Source == "" {
				errs = append(errs, fmt.Errorf("provision[%d] (file): source must be set", i))
			}
			if step.Destination == "" {
				errs = append(errs, fmt.Errorf("provision[%d] (file): destination must be set", i))
			}
			if step.Mode != "" {
				if _, err := strconv.ParseUint(step.Mode, 8, 32); err != nil {
					errs = append(errs, fmt.Errorf("provision[%d] (file): invalid octal mode %q", i, step.Mode))
				}
			}
		case "shell":
			hasScript := step.Script != ""
			hasInline := len(step.Inline) > 0
			if hasScript == hasInline {
				errs = append(errs, fmt.Errorf("provision[%d] (shell): specify exactly one of script or inline", i))
			}
		default:
			errs = append(errs, fmt.Errorf("provision[%d]: unsupported type %q (supported: file, shell)", i, step.Type))
		}
	}

	for i, cmd := range cfg.HostSetup {
		if len(cmd) == 0 || strings.TrimSpace(cmd[0]) == "" {
			errs = append(errs, fmt.Errorf("host_setup[%d]: command must not be empty", i))
		}
	}

	switch cfg.Output.Compress {
	case "", "gz", "xz", "zst", "tar.gz":
	default:
		errs = append(errs, fmt.Errorf("unsupported output.compress %q (supported: gz, xz, zst, tar.gz)", cfg.Output.Compress))
	}

	switch cfg.Output.Checksum {
	case "", "sha256", "md5":
	default:
		errs = append(errs, fmt.Errorf("unsupported output.checksum %q (supported: sha256, md5)", cfg.Output.Checksum))
	}

	return errors.Join(errs...)
}

// ExpandVars replaces ${name} placeholders in s using vars.
// Literal dollar signs can be escaped as $$.
// Referencing an undefined variable returns an error.
func ExpandVars(s string, vars map[string]string) (string, error) {
	if !strings.Contains(s, "$") {
		return s, nil
	}

	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(s); {
		if s[i] != '$' {
			b.WriteByte(s[i])
			i++
			continue
		}
		if i+1 < len(s) && s[i+1] == '$' {
			b.WriteByte('$')
			i += 2
			continue
		}
		if i+1 < len(s) && s[i+1] == '{' {
			end := strings.IndexByte(s[i+2:], '}')
			if end < 0 {
				return "", fmt.Errorf("unclosed variable reference in %q", s)
			}
			name := s[i+2 : i+2+end]
			if name == "" {
				return "", fmt.Errorf("empty variable reference in %q", s)
			}
			val, ok := vars[name]
			if !ok {
				return "", fmt.Errorf("undefined variable %q in %q", name, s)
			}
			b.WriteString(val)
			i += 2 + end + 1
			continue
		}
		// Keep bare $VAR (such as $ARCHIVE_PATH or $MOUNTPOINT) intact.
		b.WriteByte('$')
		i++
	}

	return b.String(), nil
}

func expandConfig(cfg *Config, vars map[string]string) error {
	expand := func(p *string) error {
		v, err := ExpandVars(*p, vars)
		if err != nil {
			return err
		}
		*p = v
		return nil
	}
	expandSlice := func(sl []string) error {
		for i := range sl {
			if err := expand(&sl[i]); err != nil {
				return err
			}
		}
		return nil
	}

	if err := expandSlice(cfg.Source.URLs); err != nil {
		return err
	}
	for _, p := range []*string{
		&cfg.Source.Checksum,
		&cfg.Source.ChecksumURL,
		&cfg.Source.ChecksumType,
		&cfg.Source.UserAgent,
		&cfg.Image.Method,
		&cfg.Image.Path,
		&cfg.Image.Size,
		&cfg.Image.PartitionTable,
		&cfg.Image.MountPath,
		&cfg.Qemu.Binary,
		&cfg.Qemu.Destination,
		&cfg.Output.Compress,
		&cfg.Output.Checksum,
	} {
		if err := expand(p); err != nil {
			return err
		}
	}
	if err := expandSlice(cfg.Source.UnarchiveCmd); err != nil {
		return err
	}

	for i := range cfg.Image.Partitions {
		p := &cfg.Image.Partitions[i]
		for _, field := range []*string{&p.Name, &p.Type, &p.Size, &p.Filesystem, &p.Mountpoint} {
			if err := expand(field); err != nil {
				return err
			}
		}
		if err := expandSlice(p.FilesystemOptions); err != nil {
			return err
		}
		if err := expandSlice(p.MountOptions); err != nil {
			return err
		}
	}

	for i := range cfg.Chroot.Mounts {
		m := &cfg.Chroot.Mounts[i]
		if err := expand(&m.Type); err != nil {
			return err
		}
		if err := expand(&m.Source); err != nil {
			return err
		}
		if err := expand(&m.Destination); err != nil {
			return err
		}
	}
	for i := range cfg.Chroot.AdditionalMounts {
		m := &cfg.Chroot.AdditionalMounts[i]
		if err := expand(&m.Type); err != nil {
			return err
		}
		if err := expand(&m.Source); err != nil {
			return err
		}
		if err := expand(&m.Destination); err != nil {
			return err
		}
	}
	if err := expandSlice(cfg.Chroot.Env); err != nil {
		return err
	}

	for i := range cfg.HostSetup {
		if err := expandSlice(cfg.HostSetup[i]); err != nil {
			return err
		}
	}

	for i := range cfg.Provision {
		s := &cfg.Provision[i]
		for _, p := range []*string{&s.Type, &s.Source, &s.Destination, &s.Mode, &s.Script} {
			if err := expand(p); err != nil {
				return err
			}
		}
		if err := expandSlice(s.Inline); err != nil {
			return err
		}
		for k, v := range s.Env {
			ev, err := ExpandVars(v, vars)
			if err != nil {
				return err
			}
			s.Env[k] = ev
		}
	}

	return nil
}

// ResolvePath resolves path relative to baseDir when path is not absolute.
func ResolvePath(baseDir, path string) string {
	if path == "" || filepath.IsAbs(path) || baseDir == "" {
		return path
	}
	return filepath.Join(baseDir, path)
}

// CacheDirSource describes how the cache root directory was determined.
type CacheDirSource string

const (
	// CacheDirSourceFlag indicates the cache directory came from an explicit override (such as -cache-dir).
	CacheDirSourceFlag CacheDirSource = "flag"
	// CacheDirSourceEnv indicates the cache directory came from IMGBUILD_CACHE_DIR.
	CacheDirSourceEnv CacheDirSource = "env"
	// CacheDirSourceDefault indicates the cache directory came from os.UserCacheDir()/imgbuild.
	CacheDirSourceDefault CacheDirSource = "default"
)

// ResolveCacheDirInfo returns the absolute cache root directory and how it was
// selected, following the precedence: explicit override -> IMGBUILD_CACHE_DIR ->
// os.UserCacheDir()/imgbuild.
func ResolveCacheDirInfo(override string) (string, CacheDirSource, error) {
	if strings.TrimSpace(override) != "" {
		dir, err := filepath.Abs(override)
		if err != nil {
			return "", "", err
		}
		return dir, CacheDirSourceFlag, nil
	}
	if env := strings.TrimSpace(os.Getenv("IMGBUILD_CACHE_DIR")); env != "" {
		dir, err := filepath.Abs(env)
		if err != nil {
			return "", "", err
		}
		return dir, CacheDirSourceEnv, nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", "", fmt.Errorf("determine user cache dir: %w", err)
	}
	return filepath.Join(base, "imgbuild"), CacheDirSourceDefault, nil
}

// ResolveCacheDir returns the cache root directory following the precedence:
// explicit override -> IMGBUILD_CACHE_DIR -> os.UserCacheDir()/imgbuild.
func ResolveCacheDir(override string) (string, error) {
	dir, _, err := ResolveCacheDirInfo(override)
	return dir, err
}
