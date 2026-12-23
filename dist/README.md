# Graphtec Cutter — new sending program for the FC8600

Sends jobs to the shop's Graphtec FC8600-130 in place of Cutting Master 3.
One file, nothing to install: `GraphtecCutter.exe` opens its screen in a
window (same layout as RUK Cutter) and talks to the cutter over the network
(192.168.1.154, port 9100) with the same commands Cutting Master 3 sends.
Illustrator does not need to be open, and no plugin is added to it.

## Version 1.7.0 — what it does

- **Opens** Onyx cut lists (.xml, both the older Postershop and the newer
  Creekside lists, inches or hundredths of a mm) and Illustrator / PDF files
  directly. Onyx lists open turned 90° when that still fits the media.
- **Cutter**: connects over the network, reads the model, media size and the
  8 cutting conditions; follows origin / media changes made on the panel;
  Speed, Accel. (1–8) and Cut force change the cutter's own condition;
  a paused cutter (status 64) is shown as paused.
- **Registration marks**: 4-corner jobs (as Cutting Master 3) and long Onyx
  jobs with middle marks (read section by section, as Onyx does); copies of a
  mark job along the feed, each copy reading its own marks; marks lock to the
  job when moving it (unlock to shift cut lines on their own). Onyx's start
  mark (the ▶ by the barcode) is not a registration mark and is ignored; the
  Log says "1 extra mark ignored".
- **Combine**: tick jobs in the list and press Combine — they are laid out across
  the media with the least feed (turned 90° when that saves 0.25" or more), H-Gap /
  V-Gap apart, and cut in one run. Quantities count. Click a name on the board to
  move a whole job; Ctrl+Z goes back. Border and weed lines go around each job.
  Changing one of the jobs updates the combined one (after a move by hand: press
  Combine again). Separate takes it apart. Jobs with registration marks are cut on
  their own. Check that the jobs use the same material.
- **Defaults for new files** (Settings): H-Gap, V-Gap, border, weed lines, boxes,
  inside lines, clearance and position. Every file opens with these; changing a job changes
  only that job.
- **Weeding**: border (each copy or around all, as its own layer with its
  margin), lines, boxes, inside, box per line of text; small-piece and
  duplicate-line warnings.
- **Layout**: size / fit to media / position / rotate / flip, matrix copies
  with H-Gap and V-Gap (also in the ribbon), rulers on three sides, layer
  colours, editable artwork with undo.
- **Production**: big countdown timer with an estimate that learns from real
  cuts; feeds 0.5" past the job when done; the whole job is sent in one
  stream (as Onyx), with curves kept round and no extra points.

Source code: https://github.com/sevakbayatyan-ux/Graphtec

## Files

| File | What it is |
|---|---|
| `GraphtecCutter.exe` | the program — put it in its own folder (it writes `graphteccutter.json` for settings, `graphteccutter.log` and `graphteccutter-history.json` next to itself) |
| `graphsim.exe` | a pretend FC8600 for practising on any PC: run **Start simulator.bat**, then set the cutter address to `127.0.0.1:9100` in Settings. Every job it receives is saved as a picture in `received-jobs` |
| `graphcheck.exe` | command-line check: `graphcheck file.xml` prints the layers, size and cut length that would be sent |
| `docs/PROTOCOL.md` | how CM3 talks to the FC8600, decoded from the Wireshark capture |

## First run (with the cutter) — do this once, carefully

1. **Close Cutting Master 3** (its window in Illustrator). The cutter's network
   port takes one program at a time, and CM3 checks the cutter every second.
2. Double-click `GraphtecCutter.exe`. The header shows **connected**,
   **FC8600-130, V2.40** and **READY**, and the Cutter panel lists the 8
   cutting conditions read from the cutter (No. 6 is the one selected now).
   If it does not connect, run **Check connection.bat**.
3. Load scrap vinyl and set the origin on the cutter as you do for CM3.
4. Open `12x50 FOR SEVAK.ai` (or any small job) and press **Frame**: the head
   traces the job's outline with the tool up. Check it starts where you
   expect and runs the right way. **Rotate / Flip** if it does not.
5. Press **CUT** on scrap. Compare with the same job cut from CM3 (size,
   position, blade depth).

Only after step 5 looks right, use it on real jobs. Then do the same check
once with an **Onyx** cut list — Onyx lists can come turned or mirrored.

## The origin

The cutter's origin is the **front-right corner** (the job's lower-right on
screen). On screen the red **X** arrow points up (the feed direction) and the
green **Y** arrow points left (across). **Placement X / Y** move the job along
the feed / across. **Position**: *Job corner at origin* puts the job's
lower-right corner there; *Artboard at origin* keeps the artwork where it sits
on the Illustrator page (like CM3's "Use Document Origin"). **Rotate** and
**Mirror** turn the whole job.

## Left panel (every card folds)

Order: **Jobs · Layers · Page, size & placement · Matrix copies · Small pieces & warnings · Weeding**. Cut order and overcut are in **Settings → Advanced**. Warnings (duplicate lines, small pieces, marks, media width) are listed in *Small pieces & warnings* with **Select** / **Delete duplicates** buttons; the card title shows how many there are.

## Page, job size and copies

* **Page & job size**: *Paper* **Automatic** uses the media size the cutter
  measures (on connect: width across × length); **Custom** to type it.
  The media is drawn on screen from the origin to the left. **Job W / H** in
  inches or **%**, **Proportional** keeps the shape, **Fit to media** scales
  the job to the media width, **Selection only** cuts just the selected
  shapes (the rest is shown faded and can still be clicked).
* **Placement → Position**: *Lower right* (default, the job's lower-right
  corner at the origin), *Lower left* (far side of the media), *Center*
  (centred across the media), *Use document origin* (keeps the artwork's place
  on the Illustrator page). Nothing is ever placed behind the origin.
* **Matrix copies**: rows (along the feed) × columns (across, to the left),
  horizontal / vertical gap (CM3 default 0.984″). Copies are spaced by the
  copy's real size (boxes included). With **Border** on, each copy gets its own
  border (Weeding → Border: *Each copy* / *Around all*) and the gap is between
  the borders. **Limit to media** sets as
  many columns as fit. A warning shows if the job is wider than the media.
* **Box / Box lines** (edit bar, or **B** / **Shift+B**): a weed box around the
  selection, or one around each line of the selected text (rows or, for text
  running up the page, columns). The box margin comes from the Weeding card;
  a box is made smaller where needed so it **never crosses another cut line**
  or another box — the log says when that happened. Boxes go on a "Weed
  boxes" layer and can be moved, deleted or undone like any shape. A shape
  that holds more than 3 shapes (or a weed box) counts as a frame: what is
  inside stays separate objects.

## Everyday use

* **Open** (or drag files onto the window) opens:
  * **Onyx cut lists** (`.xml`, the Postershop cut list Onyx writes) — every
    cut-path layer becomes a layer; Onyx's reg marks are shown in orange.
  * **Illustrator** (`.ai`, saved with "Create PDF Compatible File" — the
    default) and **PDF**. Every filled or stroked path is cut, the way CM3
    does it. Layers come from a spot colour (CutContour…) if there is one,
    else the Illustrator layer. CM3's own `GC Reg…` layers are read as
    registration marks and never cut. Live text is not cut (outline it).
  Several files at once go into the **Jobs** list.
* **Layers**: set any layer to **skip**. The choice is remembered for that
  layer name next time.
* **Placement**: the lower-left corner of the job (weeding border included)
  goes at the cutter's origin plus this offset.
* **Cutting options**: *Inside first* (default) cuts counters and inner
  shapes before the shape around them; **Overcut** for closed shapes.
* **Condition number** (Cutter panel): **Off** sends no condition — the
  cutter uses the one selected on its panel (underlined). **1–8** switch the
  cutter to that condition for the job. The blade, speed, force and offset
  stored in the cutter are shown underneath.
* **Speed / Acceleration / Cut force / Offset** (0 = the cutter's value) are
  saved but **not sent yet**: their exact FC8600 commands must be confirmed
  first. To do that, in CM3 set Speed 20, Acceleration 2, Cut Force 15,
  Offset 1 on a media type, cut a small square, and send the Wireshark
  capture.
* **Editing** (the **Edit** group in the ribbon): click a shape to select it (a letter
  comes with its counters), Shift-click to add/remove, drag a box on empty
  space (left→right = shapes fully inside, right→left = anything touched).
  Drag or arrow keys to move (0.1″ / 1 mm, Shift ×10). Type **X / Y**
  (selection's lower-right corner from the origin) or **W / H** (🔒 keeps
  proportions). Rotate by degrees or ⟲90, flip ⇋ ⇵, **Duplicate** (Ctrl+D),
  **Delete** (Del), **Undo / Redo** (Ctrl+Z / Ctrl+Y, 50 steps). Ctrl+A
  selects all, Esc clears. Pan with right-drag or Space+drag.
* **Duplicate cut lines** — a line lying on top of an identical one (it would
  be cut twice) — are drawn **orange, dashed**. A bar above the drawing offers
  **Delete duplicates**, **Select them** or **Keep**. Nothing is deleted
  without you choosing it.
* **Weeding** (ribbon):
  * **Border** — a box around the whole job (margin in the Weeding card).
  * **Lines** — weed lines from the border in to the shapes, every *Line
    every* inches (vertical, horizontal or both), stopping *Clearance* short
    of the shapes. Each line is nudged to where it hits the fewest shapes.
  * **Boxes** — a box around each separate object (boxes that touch are
    joined), for jobs that get cut apart before weeding.
  * **Inside** — a line across counters bigger than the size given (inside
    of O, D, A…), so the slug comes out in two pieces.
  * **Small pieces** are flagged with a pink box. Limits in the **Small pieces** card:
    *Narrower than* checks the stroke width (letters of the same font and
    size are all flagged or none), *Smaller than* catches tiny dots.
* **Settings → Screen**: Dark or Light.
* **Settings → Advanced** (as CM3's Configure Cut Job): *After cutting a
  layer* — continue, or **await cutter ready** (default: each layer is sent
  when the cutter reports ready again); *After the cut job* — feed (CM3's
  default: nothing extra) or **return to origin**; *Closed contours* — as
  document / clockwise / counterclockwise; *Send job uninterrupted* (one
  connection); **Auto weld** (overlapping shapes on a layer become one
  outline); **Convert strokes to outlines** (a stroked line is cut around its
  stroke width). *After cutting a tile* and *registration marks* are kept for
  later (tiling and ARMS are not built yet).
* **View**: *Job* / *Origin* zoom, *Order* numbers every cut in the order it
  is sent, *Travel* shows the tool-up moves.
* **CUT** asks for confirmation and sends the job. The panel shows the
  sending progress, then *Cutting…* until the cutter reports ready.
* **Stop** stops sending. Whatever the cutter already received is still cut —
  press **PAUSE** on the cutter for an immediate halt, as with CM3.
* **History** tab: every job with its time and result.

## What is not in this version

* **Reading registration marks (ARMS) for print-and-cut.** Marks are found
  and shown, but the job is cut by position only. Keep using CM3 for
  print-and-cut until this is added — it needs a Wireshark capture of CM3
  cutting a reg-mark job.
* Copies / step-and-repeat, nesting, hot folders.

## Building from source

Go 1.22 or newer. `python3 tools/build_ui.py` then
`GOOS=windows go build -ldflags "-H windowsgui" ./cmd/graphteccutter`.
`go run ./cmd/graphsim` starts the simulator; `go test ./...` runs the tests
(they compare against the CM3 capture).

## "Paused on cutter" (status 64)

The FC8600 answers status 64 when it is paused or a menu is open on its panel.
While paused it does not take jobs or answer the settings questions. Press
PAUSE on the cutter (or leave the menu) until its screen shows it is ready —
Graphtec Cutter then reads the media size and conditions by itself and CUT works.
The media size and conditions are also read again whenever a file is opened
and whenever the cutter comes back to ready (for example after loading new media).

## Registration marks (print & cut)

Files with Cutting Master marks (4 corner marks) are cut by the marks:

1. Load the print with the lower-right mark near the front right of the cutter.
2. Press CUT. The cutter finds the 4 marks by itself (about 25 s), then cuts
   in line with the print and feeds past the far marks at the end.

Size, copies and placement are fixed by the marks; Rotate / Flip turn the marks
with the job (load the print turned the same way). Frame is not used
for these jobs. To cut a file with marks by position instead, untick
Settings → Advanced → Cut by registration marks.
