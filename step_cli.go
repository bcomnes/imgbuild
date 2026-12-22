package main

import (
	"fmt"
	"io"

	imgbuild "github.com/bcomnes/imgbuild/pkg"
	"github.com/bcomnes/imgbuild/pkg/termstyle"
)

func stepReporter(w io.Writer, style termstyle.Styler) imgbuild.StepReporter {
	if w == nil {
		return nil
	}
	return func(event imgbuild.StepEvent) {
		var message string
		switch event.Phase {
		case imgbuild.StepStarted:
			message = style.Step("==> " + event.Name)
		case imgbuild.StepCleanupStarted:
			message = style.Cleanup("==> Cleanup: " + event.Name)
		case imgbuild.StepCleanupFailed:
			message = style.Warn(fmt.Sprintf("warning: cleanup %q failed: %v", event.Name, event.Err))
		default:
			return
		}
		fmt.Fprintln(w, message)
	}
}
