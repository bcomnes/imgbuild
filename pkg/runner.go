package imgbuild

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"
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

// StepPhase identifies a stage event.
type StepPhase uint8

const (
	// StepStarted is emitted immediately before running a stage.
	StepStarted StepPhase = iota
	// StepCleanupStarted is emitted immediately before running a cleanup.
	StepCleanupStarted
	// StepCleanupFailed is emitted when a cleanup returns an error.
	StepCleanupFailed
)

// StepEvent describes a stage or its cleanup. Err is set for StepCleanupFailed.
type StepEvent struct {
	Name  string
	Phase StepPhase
	Err   error
}

// StepReporter receives stage events synchronously in execution order.
type StepReporter func(StepEvent)

// RunSteps executes steps in order and always runs registered cleanups in reverse
// (LIFO) order, regardless of whether all steps succeeded, failed, or were cancelled.
// A nil reporter suppresses stage and cleanup events.
func RunSteps(ctx context.Context, report StepReporter, steps []Step) error {
	emit := func(event StepEvent) {
		if report != nil {
			report(event)
		}
	}
	var cleanups []Step
	var runErr error

	for _, step := range steps {
		if ctx.Err() != nil {
			runErr = ctx.Err()
			break
		}
		emit(StepEvent{Name: step.Name, Phase: StepStarted})
		if step.Cleanup != nil {
			// Register cleanup before Run so partially-completed steps can still unwind.
			cleanups = append(cleanups, step)
		}
		if err := step.Run(ctx); err != nil {
			runErr = fmt.Errorf("step %q failed: %w", step.Name, err)
			break
		}
	}

	if runErr == nil {
		runErr = ctx.Err()
	}

	var cleanupErrs []error
	if len(cleanups) > 0 {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultCleanupTimeout)
		defer cancel()
		for _, step := range slices.Backward(cleanups) {
			emit(StepEvent{Name: step.Name, Phase: StepCleanupStarted})
			if err := step.Cleanup(cleanupCtx); err != nil {
				emit(StepEvent{Name: step.Name, Phase: StepCleanupFailed, Err: err})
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
