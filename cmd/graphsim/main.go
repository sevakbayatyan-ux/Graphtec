// graphsim pretends to be the Graphtec FC8600 (port 9100) so Graphtec
// Cutter can be tried on any PC. Received jobs are saved as SVG pictures.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"graphteccutter/internal/sim"
)

func main() {
	addr := flag.String("addr", "0.0.0.0:9100", "address to listen on")
	out := flag.String("out", "received-jobs", "folder for received jobs (SVG + commands)")
	speed := flag.Float64("speed", 8, "pretend cutting speed, inches per second (0 = instant)")
	notReady := flag.Bool("notready", false, "answer 'not ready' (as if a menu is open on the cutter)")
	flag.Parse()
	s := &sim.Sim{Addr: *addr, OutDir: *out, Speed: *speed, NotReady: *notReady, Log: func(m string) { log.Println(m) }}
	if err := s.Start(); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Pretend FC8600 listening on %s — in Graphtec Cutter Settings set the cutter address to 127.0.0.1:9100\n", s.Addr)
	fmt.Println("Type p + Enter to press PAUSE (pause / go back online).")
	paused := false
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		if strings.TrimSpace(in.Text()) == "o" {
			s.MoveOrigin(5)
			log.Printf("origin moved 5 in across")
		}
		if strings.TrimSpace(in.Text()) == "p" {
			paused = !paused
			s.SetPaused(paused)
			log.Printf("paused: %v", paused)
		}
	}
	select {}
}
