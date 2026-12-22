package bridge

import (
	"fmt"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"swiftget/engine"
)

// The icon by the clock: its words, and what closing the window does.

// TrayTip is what the icon says when the mouse rests on it.
func TrayTip(s engine.Snapshot) string {
	switch {
	case s.Running > 0:
		return fmt.Sprintf("SwiftGet: %d downloading, %s/s", s.Running, sizeWords(s.TotalSpeed))
	case s.Outside && s.Waiting > 0:
		return fmt.Sprintf("SwiftGet: %d waiting for the time you set", s.Waiting)
	case s.Waiting > 0:
		return fmt.Sprintf("SwiftGet: %d waiting", s.Waiting)
	}
	return "SwiftGet"
}

func sizeWords(b float64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1f GB", b/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MB", b/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.0f KB", b/(1<<10))
	}
	return fmt.Sprintf("%.0f B", b)
}

// KeepInTray says whether closing the window should only hide it (Settings:
// "Closing the window keeps SwiftGet running").
func (a *App) KeepInTray() bool { return !a.m.Settings().QuitOnClose }

// ShowWindow brings the window back (click on the icon, or SwiftGet started again).
func (a *App) ShowWindow() {
	if a.ctx == nil {
		return
	}
	runtime.WindowShow(a.ctx)
	runtime.WindowUnminimise(a.ctx)
	a.watch(true)
}

// HideWindow hides the window (SwiftGet keeps running by the clock).
func (a *App) HideWindow() {
	if a.ctx != nil {
		runtime.WindowHide(a.ctx)
		a.watch(false)
	}
}

// Quit closes SwiftGet for real.
func (a *App) Quit() {
	if a.ctx != nil {
		runtime.Quit(a.ctx)
	}
}
