package imgbuild

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/bcomnes/imgbuild/pkg/termstyle"
)

const defaultCleanupTimeout = 30 * time.Second

// Step represents a single build stage with an optional LIFO cleanup handler.
type Step struct {
	// Name identifies the step in logs and error messages.
	Name string
	// Run executes the step.
	Run func(ctx context.Context) error
	// Cleanup undoes side effects created by Run. It is invoked in LIFO order
	// for every step whose Run was started (even if Run failed partially),
	// receiving a bounded detached context so teardown completes even after cancellation.
	Cleanup func(ctx context.Context) error
}

// RunSteps executes steps in order and always runs registered cleanups in reverse
// (LIFO) order, regardless of whether all steps succeeded, failed, or were cancelled.
func RunSteps(ctx context.Context, log io.Writer, steps []Step) error {
	return runSteps(ctx, log, termstyle.Detect(log), steps)
}

func runSteps(ctx context.Context, log io.Writer, style termstyle.Styler, steps []Step) error {
	var cleanups []Step
	var runErr error

	for _, step := range steps {
		if ctx.Err() != nil {
			runErr = ctx.Err()
			break
		}
		logf(log, "%s\n", style.Step("==> "+step.Name))
		if step.Cleanup != nil {
			// Register cleanup before Run so partially-completed steps can still unwind.
			cleanups = append(cleanups, step)
		}
		if err := step.Run(ctx); err != nil {
			runErr = fmt.Errorf("step %q failed: %w", step.Name, err)
			break
		}
	}

	var cleanupErrs []error
	if len(cleanups) > 0 {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultCleanupTimeout)
		defer cancel()
		for _, step := range slices.Backward(cleanups) {
			logf(log, "%s\n", style.Cleanup("==> Cleanup: "+step.Name))
			if err := step.Cleanup(cleanupCtx); err != nil {
				logf(log, "%s\n", style.Warn(fmt.Sprintf("warning: cleanup %q failed: %v", step.Name, err)))
				cleanupErrs = append(cleanupErrs, fmt.Errorf("cleanup %q: %w", step.Name, err))
			}
		}
	}

	if runErr != nil {
		return runErr
	}
	if len(cleanupErrs) > 0 {
		return errors.Join(cleanupErrs...)
	}
	return nil
}

func logf(w io.Writer, format string, args ...any) {
	if w == nil {
		return
	}
	_, _ = fmt.Fprintf(w, format, args...)
}
