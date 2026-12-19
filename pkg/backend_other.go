//go:build !linux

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

func (unsupportedBackend) Customize(_ context.Context, _ *Config, _ string, _ BuildOptions) error {
	return fmt.Errorf("no default image customization backend implemented yet for %s/%s", runtime.GOOS, runtime.GOARCH)
}
