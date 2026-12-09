// Graphtec Cutter: sends Onyx and Illustrator jobs to the Graphtec FC8600
// over the network, in place of Cutting Master 3.
package main

import (
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"

	"graphteccutter/internal/app"
)

func main() {
	noWindow := flag.Bool("nowindow", false, "only run the server (open the address in a browser)")
	port := flag.Int("port", 48651, "local port for the screen")
	dirFlag := flag.String("dir", "", "folder for settings, log and history (default: next to the program)")
	flag.Parse()

	dir := *dirFlag
	if dir == "" {
		exe, _ := os.Executable()
		dir = filepath.Dir(exe)
	}
	a := app.New(dir)
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			fatal("cannot start: " + err.Error())
		}
	}
	url := "http://" + ln.Addr().String() + "/"
	srv := &http.Server{Handler: a.Handler()}
	go srv.Serve(ln)
	a.Start()
	if *noWindow {
		fmt.Println("Graphtec Cutter running at", url)
		done := make(chan struct{})
		a.Quit = func() { close(done) }
		<-done
		return
	}
	runWindow(a, url)
}
