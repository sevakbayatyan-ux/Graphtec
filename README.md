# Graphtec Cutter

Control program for the Graphtec FC8600 cutting plotter (replaces Cutting Master 3), built for Axiom Print.

- Opens Onyx cut lists (.xml) and Illustrator / PDF files directly — no Illustrator plugin
- Connects over LAN (GP-GL on TCP port 9100)
- Weeding: border, lines, boxes, inside, box lines; small-piece and duplicate-line warnings
- Registration marks: 4-corner (as Cutting Master 3) and long Onyx jobs with middle marks, read section by section
- Matrix copies, editable artwork, rulers, time estimate that learns from real cuts, simulator for testing

## Build (Windows)

    go build -ldflags "-H windowsgui" -o GraphtecCutter.exe ./cmd/graphteccutter

The UI lives in `ui/index.src.html`; after changing it run `python tools/build_ui.py` before building.
`go test ./...` runs the tests. `dist/docs/PROTOCOL.md` holds everything learned from the Cutting Master 3 and Onyx captures.
