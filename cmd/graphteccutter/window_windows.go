//go:build windows

package main

import (
	"os/exec"
	"syscall"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"

	"graphteccutter/internal/app"
)

func runWindow(a *app.App, url string) {
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus: true,
		WindowOptions: webview2.WindowOptions{
			Title:  "Graphtec Cutter",
			Width:  1500,
			Height: 920,
			Center: true,
			IconId: 1,
		},
	})
	if w == nil {
		// WebView2 runtime missing: use the default browser instead.
		exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
		done := make(chan struct{})
		a.Quit = func() { close(done) }
		<-done
		return
	}
	defer w.Destroy()
	a.Quit = func() { w.Dispatch(func() { w.Terminate() }) }
	w.SetSize(1500, 920, webview2.HintNone)
	maximize(w.Window())
	w.Navigate(url)
	w.Run()
}

func fatal(msg string) {
	user32 := syscall.NewLazyDLL("user32.dll")
	box := user32.NewProc("MessageBoxW")
	t, _ := syscall.UTF16PtrFromString("Graphtec Cutter")
	m, _ := syscall.UTF16PtrFromString(msg)
	box.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10)
	panic(msg)
}

func maximize(hwnd unsafe.Pointer) {
	user32 := syscall.NewLazyDLL("user32.dll")
	show := user32.NewProc("ShowWindow")
	show.Call(uintptr(hwnd), 3) // SW_MAXIMIZE
}
