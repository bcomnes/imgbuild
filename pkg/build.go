package imgbuild

import (
	"context"
	"errors"
	"io"
	"net/http"
)

// BuildOptions configures a Build run.
type BuildOptions struct {
	// CacheDir overrides the default cache directory.
	CacheDir string
	// NoQemu disables cross-architecture QEMU/binfmt setup.
	NoQemu bool
	// VMKernel overrides the embedded macOS microVM kernel path.
	VMKernel string
	// VMInitramfs overrides the embedded macOS microVM initramfs path.
	VMInitramfs string
	// HTTPClient optionally overrides the HTTP client used for downloads.
	HTTPClient *http.Client
	// Runner optionally overrides external OS command execution.
	Runner CommandRunner
	// Backend optionally overrides the platform default execution backend.
	Backend Backend
	// Stdout receives live output from provisioning scripts and status logs.
	Stdout io.Writer
	// Stderr receives warnings and error output.
	Stderr io.Writer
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
type Backend interface {
	// Customize modifies imagePath in-place according to cfg.
	Customize(ctx context.Context, cfg *Config, imagePath string, opts BuildOptions) error
}

// GuestOptions configures RunGuest inside the macOS microVM.
type GuestOptions struct {
	// Device is the block device path inside the microVM (defaults to "/dev/vda").
	Device string
	// Runner optionally overrides external OS command execution.
	Runner CommandRunner
	// Stdout receives live logs and provisioning output.
	Stdout io.Writer
	// Stderr receives errors and warnings.
	Stderr io.Writer
}

// Build downloads, extracts, customizes, and packages a flashable disk image.
func Build(ctx context.Context, cfg *Config, opts BuildOptions) (*BuildResult, error) {
	if err := Validate(cfg); err != nil {
		return nil, err
	}
	return nil, errors.New("build backend not yet implemented")
}

// RunGuest executes the customization job inside the ephemeral Linux microVM.
func RunGuest(ctx context.Context, jobPath string, opts GuestOptions) error {
	return errors.New("guest runner not yet implemented")
}
