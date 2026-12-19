package imgbuild

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestRunStepsLIFOCleanupOnFailure(t *testing.T) {
	var order []string
	var logs bytes.Buffer

	steps := []Step{
		{
			Name: "step1",
			Run: func(ctx context.Context) error {
				order = append(order, "run1")
				return nil
			},
			Cleanup: func() error {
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
			Cleanup: func() error {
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
			Cleanup: func() error {
				order = append(order, "clean3")
				return nil
			},
		},
	}

	err := RunSteps(context.Background(), &logs, steps)
	if err == nil {
		t.Fatal("expected error from step2")
	}

	want := []string{"run1", "run2", "clean2", "clean1"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("execution order = %v, want %v", order, want)
	}
}

func TestRunStepsCleanupErrorStillRunsRemainingCleanups(t *testing.T) {
	var cleaned []string
	steps := []Step{
		{
			Name: "a",
			Run:  func(ctx context.Context) error { return nil },
			Cleanup: func() error {
				cleaned = append(cleaned, "a")
				return nil
			},
		},
		{
			Name: "b",
			Run:  func(ctx context.Context) error { return nil },
			Cleanup: func() error {
				cleaned = append(cleaned, "b")
				return errors.New("umount busy")
			},
		},
	}

	err := RunSteps(context.Background(), nil, steps)
	if err == nil {
		t.Fatal("expected cleanup error")
	}
	want := []string{"b", "a"}
	if !reflect.DeepEqual(cleaned, want) {
		t.Fatalf("cleanup order = %v, want %v", cleaned, want)
	}
}
