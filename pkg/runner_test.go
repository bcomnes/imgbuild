package imgbuild

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestRunStepsLIFOCleanupOnFailure(t *testing.T) {
	var order []string
	var events []StepEvent

	steps := []Step{
		{
			Name: "step1",
			Run: func(ctx context.Context) error {
				order = append(order, "run1")
				return nil
			},
			Cleanup: func(ctx context.Context) error {
				order = append(order, "clean1")
				return nil
			},
		},
		{
			Name: "step2",
			Run: func(ctx context.Context) error {
				order = append(order, "run2")
				return errors.New("boom")
			},
			Cleanup: func(ctx context.Context) error {
				order = append(order, "clean2")
				return nil
			},
		},
		{
			Name: "step3",
			Run: func(ctx context.Context) error {
				order = append(order, "run3")
				return nil
			},
			Cleanup: func(ctx context.Context) error {
				order = append(order, "clean3")
				return nil
			},
		},
	}

	err := RunSteps(context.Background(), func(event StepEvent) { events = append(events, event) }, steps)
	if err == nil {
		t.Fatal("expected error from step2")
	}

	wantEvents := []StepEvent{{Name: "step1", Phase: StepStarted}, {Name: "step2", Phase: StepStarted}, {Name: "step2", Phase: StepCleanupStarted}, {Name: "step1", Phase: StepCleanupStarted}}
	if !slices.EqualFunc(events, wantEvents, func(got, want StepEvent) bool {
		return got.Name == want.Name && got.Phase == want.Phase && errors.Is(got.Err, want.Err)
	}) {
		t.Fatalf("events = %+v, want %+v", events, wantEvents)
	}

	want := []string{"run1", "run2", "clean2", "clean1"}
	if !slices.Equal(order, want) {
		t.Fatalf("execution order = %v, want %v", order, want)
	}
}

func TestRunStepsCleanupErrorStillRunsRemainingCleanups(t *testing.T) {
	var cleaned []string
	var failure StepEvent
	cleanupErr := errors.New("umount busy")
	steps := []Step{
		{
			Name: "a",
			Run:  func(ctx context.Context) error { return nil },
			Cleanup: func(ctx context.Context) error {
				cleaned = append(cleaned, "a")
				return nil
			},
		},
		{
			Name: "b",
			Run:  func(ctx context.Context) error { return nil },
			Cleanup: func(ctx context.Context) error {
				cleaned = append(cleaned, "b")
				return cleanupErr
			},
		},
	}

	err := RunSteps(context.Background(), func(event StepEvent) {
		if event.Phase == StepCleanupFailed {
			failure = event
		}
	}, steps)
	if failure.Name != "b" || failure.Err != cleanupErr {
		t.Fatalf("cleanup failure event = %+v", failure)
	}
	if err == nil {
		t.Fatal("expected cleanup error")
	}
	want := []string{"b", "a"}
	if !slices.Equal(cleaned, want) {
		t.Fatalf("cleanup order = %v, want %v", cleaned, want)
	}
}

func TestRunStepsCleanupReceivesDetachedBoundedContextOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var cleanupSawLiveCtx bool
	var cleanupHadDeadline bool

	err := RunSteps(ctx, nil, []Step{
		{
			Name: "cancel-step",
			Run: func(ctx context.Context) error {
				cancel()
				return ctx.Err()
			},
			Cleanup: func(cctx context.Context) error {
				cleanupSawLiveCtx = cctx.Err() == nil
				_, cleanupHadDeadline = cctx.Deadline()
				return nil
			},
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunSteps error = %v, want context.Canceled", err)
	}
	if !cleanupSawLiveCtx || !cleanupHadDeadline {
		t.Fatalf("cleanup context live=%v hasDeadline=%v, want both true", cleanupSawLiveCtx, cleanupHadDeadline)
	}
}
