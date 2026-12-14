//go:build !windows

package ui

import "fyne.io/fyne/v2"

// screenWidth is only implemented on Windows; callers fall back to a default.
func screenWidth(win fyne.Window) (width float32, ok bool) { return 0, false }
