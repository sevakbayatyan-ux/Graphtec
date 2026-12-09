//go:build !windows

package main

import (
	"fmt"
	"os"

	"graphteccutter/internal/app"
)

func runWindow(a *app.App, url string) {
	fmt.Println("Graphtec Cutter running at", url)
	done := make(chan struct{})
	a.Quit = func() { close(done) }
	<-done
}

func fatal(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	os.Exit(1)
}
