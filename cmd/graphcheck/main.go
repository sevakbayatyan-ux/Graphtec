// graphcheck prints what Graphtec Cutter would send for a file:
//
//	graphcheck file.xml|file.ai [-cond 6] [-border] [-lines vertical] [-out job.txt]
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"graphteccutter/internal/gpgl"
	"graphteccutter/internal/importer"
	"graphteccutter/internal/plan"
)

func main() {
	cond := flag.Int("cond", 6, "cutting condition 1-8")
	border := flag.Bool("border", false, "add a weed border")
	lines := flag.String("lines", "", "weed lines: vertical, horizontal or both")
	out := flag.String("out", "", "write the commands to this file (default: summary only)")
	flag.Parse()
	if flag.NArg() < 1 {
		fmt.Println("usage: graphcheck [-cond 6] [-border] [-lines vertical] [-out job.txt] file.xml|file.ai|file.pdf")
		os.Exit(2)
	}
	data, err := os.ReadFile(flag.Arg(0))
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	d, err := importer.Open(flag.Arg(0), data)
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	o := plan.Defaults()
	o.Weed.Border = *border
	o.Weed.Lines = *lines
	p := plan.Build(d, o)
	cmds := gpgl.Commands(p, *cond, false)
	fmt.Printf("%s (%s)\n", d.Name, d.Format)
	for _, l := range d.Layers {
		kind := ""
		if l.Marks {
			kind = " [registration marks — not cut]"
		}
		fmt.Printf("  layer %-40q %d%s\n", l.Name, l.Count, kind)
	}
	for k, v := range d.Info {
		fmt.Printf("  %s: %s\n", k, v)
	}
	for _, w := range d.Warnings {
		fmt.Println("  WARNING:", w)
	}
	fmt.Printf("job %.2f × %.2f in, %d shapes, %d weeding cuts, %d small pieces, cut %.1f in, travel %.1f in\n",
		p.Bounds.W(), p.Bounds.H(), p.Shapes, p.WeedCount, p.Small, p.CutLen, p.TravelLen)
	fmt.Printf("%d commands, %d blocks\n", len(cmds), len(gpgl.Blocks(cmds, 1900)))
	if *out != "" {
		os.WriteFile(*out, []byte(strings.Join(cmds, "\n")+"\n"), 0644)
		fmt.Println("written to", *out)
	}
}
