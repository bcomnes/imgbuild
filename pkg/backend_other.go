//go:build !linux && !darwin

package imgbuild

import (
	"context"
	"fmt"
	"runtime"
)

type unsupportedBackend struct{}

func defaultBackend() Backend {
	return unsupportedBackend{}
}

func resolvePlatformBackend(_ string) (Backend, error) {
	return nil, fmt.Errorf("unsupported platform %s/%s; imgbuild supports linux and darwin", runtime.GOOS, runtime.GOARCH)
}

// Preflight returns an unsupported-platform error on non-Linux, non-macOS hosts.
func (unsupportedBackend) Preflight(_ context.Context, _ *Config, _ BuildOptions) error {
	return fmt.Errorf("unsupported platform %s/%s; imgbuild supports linux and darwin", runtime.GOOS, runtime.GOARCH)
}

// Customize returns an unsupported-platform error on non-Linux, non-macOS hosts.
func (unsupportedBackend) Customize(_ context.Context, _ *Config, _ CustomizeInput, _ BuildOptions) error {
	return fmt.Errorf("unsupported platform %s/%s; imgbuild supports linux and darwin", runtime.GOOS, runtime.GOARCH)
}
