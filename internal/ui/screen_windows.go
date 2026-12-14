//go:build windows

package ui

import (
	"syscall"
	"unsafe"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver"
)

// screenWidth returns the width, in Fyne units, of the monitor showing win.
// ok is false when the native window or monitor cannot be queried.
func screenWidth(win fyne.Window) (width float32, ok bool) {
	nw, isNative := win.(driver.NativeWindow)
	if !isNative || win.Canvas() == nil {
		return 0, false
	}
	var pixels int32
	nw.RunNative(func(ctx any) {
		wctx, isWin := ctx.(driver.WindowsWindowContext)
		if !isWin || wctx.HWND == 0 {
			return
		}
		const monitorDefaultToNearest = 2
		type rect struct{ Left, Top, Right, Bottom int32 }
		type monitorInfo struct {
			CbSize    uint32
			RcMonitor rect
			RcWork    rect
			DwFlags   uint32
		}
		user32 := syscall.NewLazyDLL("user32.dll")
		monitor, _, _ := user32.NewProc("MonitorFromWindow").Call(wctx.HWND, monitorDefaultToNearest)
		if monitor == 0 {
			return
		}
		info := monitorInfo{CbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
		if r, _, _ := user32.NewProc("GetMonitorInfoW").Call(monitor, uintptr(unsafe.Pointer(&info))); r == 0 {
			return
		}
		pixels = info.RcMonitor.Right - info.RcMonitor.Left
	})
	scale := win.Canvas().Scale()
	if pixels <= 0 || scale <= 0 {
		return 0, false
	}
	return float32(pixels) / scale, true
}
