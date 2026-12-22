package imgbuild

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/bcomnes/imgbuild/pkg/progress"
)

// ErrUnsupportedBackend is returned by ResolveBackend when an unrecognized backend name is requested.
var ErrUnsupportedBackend = errors.New("unsupported backend")

// BuildOptions configures a Build run.
type BuildOptions struct {
	// CacheDir overrides the default cache directory.
	CacheDir string
	// NoQemu disables cross-architecture QEMU/binfmt setup.
	NoQemu bool
	// VMKernel overrides the embedded microVM kernel path (macOS or Linux VM backend).
	VMKernel string
	// VMInitramfs overrides the embedded microVM initramfs path (macOS or Linux VM backend).
	VMInitramfs string
	// HTTPClient optionally overrides the HTTP client used for downloads.
	HTTPClient *http.Client
	// DownloadProgress optionally receives structured download updates.
	DownloadProgress progress.Reporter
	// Runner optionally overrides external OS command execution.
	Runner CommandRunner
	// Backend optionally overrides the platform default execution backend.
	Backend Backend
	// Stdout receives live output from provisioning scripts and status logs. Nil discards output.
	Stdout io.Writer
	// StepReporter optionally receives customization stage and cleanup events.
	StepReporter StepReporter
	// Stderr receives warnings and error output. Nil discards output.
	Stderr io.Writer
}

// CustomizeInput carries the prepared host disk image and optional rootfs archive
// passed by Build to Backend.Customize.
type CustomizeInput struct {
	// ImagePath is the raw disk image file to modify in place.
	ImagePath string
	// SourceArchivePath is the local rootfs archive path when cfg.Image.Method == "new".
	SourceArchivePath string
}

// BuildResult reports the final artifacts written by Build.
type BuildResult struct {
	// ImagePath is the path to the customized raw image (empty if removed via keep_raw=false).
	ImagePath string
	// OutputPath is the final deliverable path (compressed file if output.compress is set, else ImagePath).
	OutputPath string
	// ChecksumPath is the generated checksum file path, if output.checksum is set.
	ChecksumPath string
	// Checksum is the lowercase hex digest of OutputPath, if output.checksum is set.
	Checksum string
}

// Backend executes the Linux disk-customization stage (resize, mount, chroot, provision, unmount).
//
// Built-in implementations include LinuxBackend (native root chroot on Linux),
// LinuxVMBackend (rootless KVM microVM on Linux), and DarwinBackend
// (Virtualization.framework microVM on macOS). Callers can obtain the default
// or a named implementation via ResolveBackend or supply a custom Backend in BuildOptions.
type Backend interface {
	// Preflight validates host prerequisites, backend flags, and platform support
	// before Build downloads, extracts, or modifies any disk image.
	Preflight(ctx context.Context, cfg *Config, opts BuildOptions) error
	// Customize modifies the raw disk image at input.ImagePath in place according to cfg.
	// Implementations must honor ctx cancellation and ensure all guest/chroot mounts
	// and disk attachments are flushed and released before returning.
	Customize(ctx context.Context, cfg *Config, input CustomizeInput, opts BuildOptions) error
}

// GuestOptions configures RunGuest inside the ephemeral Linux microVM.
type GuestOptions struct {
	// Device is the block device path inside the microVM (defaults to "/dev/vda").
	Device string
	// Runner optionally overrides external OS command execution.
	Runner CommandRunner
	// Stdout receives live logs and provisioning output.
	Stdout io.Writer
	// StepReporter optionally receives customization stage and cleanup events.
	StepReporter StepReporter
	// Stderr receives errors and warnings.
	Stderr io.Writer
}

// ResolveBackend returns the execution Backend selected by name ("", "native", or "vm")
// for the current operating system. An empty name selects the platform default
// (LinuxBackend on Linux, DarwinBackend on macOS).
func ResolveBackend(name string) (Backend, error) {
	normalized := strings.ToLower(strings.TrimSpace(name))
	switch normalized {
	case "", "native", "vm":
		return resolvePlatformBackend(normalized)
	default:
		return nil, fmt.Errorf("%w %q (supported: native, vm)", ErrUnsupportedBackend, name)
	}
}

// Build downloads, extracts, customizes, and packages a flashable disk image.
func Build(ctx context.Context, cfg *Config, opts BuildOptions) (*BuildResult, error) {
	if err := Validate(cfg); err != nil {
		return nil, err
	}

	if opts.Runner == nil {
		opts.Runner = OSCommandRunner{}
	}
	if opts.Stdout == nil {
		opts.Stdout = io.Discard
	}
	if opts.Stderr == nil {
		opts.Stderr = io.Discard
	}

	cacheDir, err := ResolveCacheDir(opts.CacheDir)
	if err != nil {
		return nil, err
	}
	opts.CacheDir = cacheDir

	backend := opts.Backend
	if backend == nil {
		backend = defaultBackend()
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := backend.Preflight(ctx, cfg, opts); err != nil {
		return nil, err
	}

	sourcePath, err := FetchSource(ctx, cfg.Source, cfg.BaseDir, DownloadOptions{
		CacheDir:         cacheDir,
		HTTPClient:       opts.HTTPClient,
		Runner:           opts.Runner,
		Log:              opts.Stdout,
		DownloadProgress: opts.DownloadProgress,
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	imagePath := ResolvePath(cfg.BaseDir, cfg.Image.Path)
	customizeInput := CustomizeInput{ImagePath: imagePath}
	if cfg.Image.Method == "new" {
		if err := CreateSparseImage(imagePath, cfg.Image.SizeBytes, opts.Stdout); err != nil {
			return nil, fmt.Errorf("create base image: %w", err)
		}
		customizeInput.SourceArchivePath = sourcePath
	} else {
		if err := ExtractImage(ctx, sourcePath, imagePath, cfg.Source.UnarchiveCmd, opts.Runner, opts.Stdout); err != nil {
			return nil, fmt.Errorf("extract base image: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if err := backend.Customize(ctx, cfg, customizeInput, opts); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return PackageOutput(ctx, opts.Runner, imagePath, cfg.Output, opts.Stdout)
}
