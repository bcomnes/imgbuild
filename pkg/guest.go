package imgbuild

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bcomnes/imgbuild/pkg/fsutil"
)

const (
	guestMountRoot  = "/mnt/host"
	guestSourceRoot = "/mnt/source"
)

// GuestJob is the serialized payload exchanged between the host (over VirtioFS on macOS
// or virtio-9p on Linux) and the ephemeral Linux microVM guest.
type GuestJob struct {
	// Config is the resolved build configuration with paths rewritten to guest mount locations.
	Config *Config `json:"config"`
	// SourceArchive is the guest path to the rootfs tarball (under /mnt/source) when image.method="new".
	SourceArchive string `json:"source_archive,omitempty"`
	// NoQemu disables cross-architecture emulation inside the guest.
	NoQemu bool `json:"no_qemu,omitempty"`
	// GrowApplied reports whether the host grew the raw disk image before booting the VM.
	GrowApplied bool `json:"grow_applied,omitempty"`
	// Term forwards the host TERM value into the microVM guest environment.
	Term string `json:"term,omitempty"`
	// Color controls whether the guest emits ANSI color output on the serial console.
	Color *bool `json:"color,omitempty"`
	// StatusFile is the filename inside the shared directory where RunGuest writes GuestStatus.
	StatusFile string `json:"status_file"`
}

// GuestStatus reports the structured completion status written by RunGuest before VM poweroff.
type GuestStatus struct {
	// OK is true when the guest customization pipeline succeeded.
	OK bool `json:"ok"`
	// Error holds the failure message when OK is false.
	Error string `json:"error,omitempty"`
}

// StageGuestJob copies all referenced provisioning files and scripts into stageDir,
// rewrites their paths to /mnt/host/..., and writes job.json into stageDir.
// When sourceArchiveName is non-empty (image.method="new"), GuestJob.SourceArchive is set to /mnt/source/<sourceArchiveName>.
func StageGuestJob(cfg *Config, stageDir string, noQemu, growApplied bool, sourceArchiveName ...string) (string, error) {
	var srcName string
	if len(sourceArchiveName) > 0 {
		srcName = sourceArchiveName[0]
	}
	return stageGuestJob(cfg, stageDir, noQemu, growApplied, srcName, nil)
}

func stageGuestJob(cfg *Config, stageDir string, noQemu, growApplied bool, sourceArchiveName string, color *bool) (string, error) {
	if cfg == nil {
		return "", errors.New("config is nil")
	}
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return "", fmt.Errorf("create guest staging dir: %w", err)
	}

	guestCfg := cloneConfigForGuest(cfg)
	guestCfg.BaseDir = guestMountRoot

	for i := range guestCfg.Provision {
		step := &guestCfg.Provision[i]
		stepDirName := fmt.Sprintf("step-%d", i)
		hostStepDir := filepath.Join(stageDir, "files", stepDirName)

		switch step.Type {
		case "file":
			src := ResolvePath(cfg.BaseDir, step.Source)
			dstName := filepath.Base(src)
			hostDst := filepath.Join(hostStepDir, dstName)
			if err := fsutil.CopyPathRecursive(src, hostDst); err != nil {
				return "", fmt.Errorf("stage provision[%d] file %q: %w", i, src, err)
			}
			step.Source = filepath.ToSlash(filepath.Join(guestMountRoot, "files", stepDirName, dstName))
		case "shell":
			if step.Script != "" {
				src := ResolvePath(cfg.BaseDir, step.Script)
				dstName := filepath.Base(src)
				hostDst := filepath.Join(hostStepDir, dstName)
				if err := fsutil.CopyPathRecursive(src, hostDst); err != nil {
					return "", fmt.Errorf("stage provision[%d] script %q: %w", i, src, err)
				}
				step.Script = filepath.ToSlash(filepath.Join(guestMountRoot, "files", stepDirName, dstName))
			}
		}
	}

	var guestSource string
	if sourceArchiveName != "" {
		guestSource = filepath.ToSlash(filepath.Join(guestSourceRoot, sourceArchiveName))
	}

	job := GuestJob{
		Config:        guestCfg,
		SourceArchive: guestSource,
		NoQemu:        noQemu,
		GrowApplied:   growApplied,
		Term:          os.Getenv("TERM"),
		Color:         color,
		StatusFile:    "status.json",
	}

	data, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal guest job: %w", err)
	}
	jobPath := filepath.Join(stageDir, "job.json")
	if err := os.WriteFile(jobPath, data, 0o644); err != nil {
		return "", fmt.Errorf("write guest job %s: %w", jobPath, err)
	}
	return jobPath, nil
}

// ReadGuestStatus reads the GuestStatus written by RunGuest from stageDir.
func ReadGuestStatus(stageDir, statusFile string) (*GuestStatus, error) {
	if statusFile == "" {
		statusFile = "status.json"
	}
	data, err := os.ReadFile(filepath.Join(stageDir, statusFile))
	if err != nil {
		return nil, err
	}
	var st GuestStatus
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("parse guest status: %w", err)
	}
	return &st, nil
}

// RunGuest loads a GuestJob JSON file and runs the Linux customization pipeline
// directly against the microVM VirtIO block device (default /dev/vda).
func RunGuest(ctx context.Context, jobPath string, opts GuestOptions) error {
	data, err := os.ReadFile(jobPath)
	if err != nil {
		return fmt.Errorf("read guest job %s: %w", jobPath, err)
	}

	var job GuestJob
	if err := json.Unmarshal(data, &job); err != nil {
		return fmt.Errorf("parse guest job %s: %w", jobPath, err)
	}
	if job.Config == nil {
		return errors.New("guest job missing config")
	}
	if job.Config.BaseDir == "" {
		job.Config.BaseDir = filepath.Dir(jobPath)
	}

	if job.Term != "" && !hasEnvKey(job.Config.Chroot.Env, "TERM") {
		job.Config.Chroot.Env = append(job.Config.Chroot.Env, "TERM="+job.Term)
	}

	device := opts.Device
	if device == "" {
		device = "/dev/vda"
	}

	runErr := RunLinuxPipeline(ctx, job.Config, LinuxPipelineOptions{
		CustomizeInput: CustomizeInput{SourceArchivePath: job.SourceArchive},
		DirectDevice:   device,
		GrowApplied:    job.GrowApplied,
		NoQemu:         job.NoQemu,
		Color:          job.Color,
		Runner:         opts.Runner,
		Stdout:         opts.Stdout,
		Stderr:         opts.Stderr,
	})

	status := GuestStatus{OK: runErr == nil}
	if runErr != nil {
		status.Error = runErr.Error()
	}
	if job.StatusFile != "" {
		statusPath := filepath.Join(filepath.Dir(jobPath), job.StatusFile)
		if stBytes, mErr := json.MarshalIndent(status, "", "  "); mErr == nil {
			_ = os.WriteFile(statusPath, stBytes, 0o644)
		}
	}

	return runErr
}

func hasEnvKey(env []string, key string) bool {
	return slices.ContainsFunc(env, func(entry string) bool {
		k, _, _ := strings.Cut(entry, "=")
		return k == key
	})
}

func cloneConfigForGuest(cfg *Config) *Config {
	data, _ := json.Marshal(cfg)
	var out Config
	_ = json.Unmarshal(data, &out)
	out.Image.SizeBytes = cfg.Image.SizeBytes
	return &out
}
