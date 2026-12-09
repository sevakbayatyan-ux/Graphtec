# Graphtec FC8600 network protocol (as used by Cutting Master 3)

Decoded from a Wireshark capture of Cutting Master 3 V2.2 sending a plain
(no reg marks) 22 × 40 in job to the shop's FC8600-130, firmware V2.40.

## Network

| Device | Address |
|---|---|
| FC8600-130 | 192.168.1.154, **TCP port 9100** (raw), DHCP on |
| PC (CM3) | 192.168.1.118 |
| CM3 licence server | 192.168.1.235 port 1947 (Sentinel dongle) — not needed by Graphtec Cutter |

CM3 opens a **new TCP connection for every exchange** (status check, reading
the settings, each chunk of a job) and closes it afterwards. The cutter
advertises an 8 KB receive window: when its buffer is full, TCP simply waits,
so the PC can never overrun it.

## Framing

* Every request starts with `ESC . v :` (`1B 2E 76 3A`) — no reply.
* Device-control queries are `ESC . <cmd> :` and are answered with one
  reply ending in ETX (`03`), right-aligned in 5 characters: `"    0" 03`.
* Text commands end with ETX (`03`). `TC2xxx` commands are queries and get a
  reply; everything else (TC1xxx, TC38, M, D, L, B) gets none.

## Queries

| Request | Reply seen | Meaning |
|---|---|---|
| `ESC.C1:` | `0` / `8` / `4` | status: 0 ready, 8 working (data in buffer / cutting), 4 not ready (seen while a menu was open before the job) |
| `ESC.C2;1:` | `0` | polled ~70× (every ~30 ms) before a job until it answers 0 |
| `ESC.C31;9:` | `FC8600-130, V2.40` | model and firmware |
| `ESC.C31;16:` | `3` | ? |
| `ESC.C31;20:`, `;29:`, `;60:` | `0` | ? |
| `TC2008,1,3` | `0, 0, 5476240, 264700` | ? (area/counter) |
| `TC2009,5` | the full settings list, `CONDITIONS FC8600-130 Ver2.40-STD …` | conditions 1–8 (tool, speed, force, accel., offset…), [TOOLS], [ARMS], [AREA], [MEDIA], [INTERFACE], [LAN], [COMMAND], … — ~4.4 KB, ends `\r\n\r\n` 03 |
| `TC2002,1` | `6` | the condition selected on the cutter |
| `TC2006,1` | `0` | (ends the settings read) |

CM3's read sequence: conn 1 `ESC.C1:` `ESC.C31;9:` …; conn 2 `ESC.C1:`
`ESC.C31;16:` `ESC.C31;20:` `TC2008,1,3` `TC2009,5` `TC2002,1` `ESC.C31;29:`
`TC2006,1`.

## A job

```
conn 1: ESC.v: ESC.C1:                → 0
        (ESC.v: ESC.C2;1: → 0) × n
        ESC.v: TC38 03 TC1002,1,6 03 L0,0,0,0,0 03 B400 03 M5905.80,40203.20 03 D5789.64,39997.32 03 …
        ESC.v: D… 03 D… 03 …          (blocks of ~1.9 KB, whole commands)
        … up to ~24 KB, then close
conn 2: ESC.v: ESC.C1:                → 8
        ESC.v: D… …                   (next ~10–25 KB), close
…
```

* `TC1002,1,n` selects cutting condition n (CM3 sent the one already
  selected, 6). `TC38`, `L0,0,0,0,0` (line type solid) and `B400` are sent
  unchanged.
* `M x,y` = move with the tool up, `D x,y` = cut to. Closed shapes end with a
  `D` back to their start point.
* Units: **1016 steps per inch** (cutter setting STEP SIZE = 1016P/INCH),
  origin lower-left, X along the artwork's width, Y along its height (the job
  appeared upright: X 0.25–22.25 in, Y 4.63–44.63 in). Numbers are written
  with up to 2 decimals (`11118`, `12051.40`).
* No end-of-job command: after the last `D` the cutter finishes from its
  buffer. CM3 then checks `ESC.C1:` every ~1.4 s (`8` while cutting).
* The whole 41-shape job (≈ 100 KB) left the PC in about 4 seconds.

## Not yet seen

Reading registration marks (ARMS, mark type 2, 0.787″ marks) — needs a
capture of CM3 cutting a reg-mark job.

## Registration marks (ARMS) — from capture 2.pcapng (2026-11-13), partial

Sequence CM3 sends before a reg-mark job (each on its own connection):

    ESC.C1:            -> "    0"   ready
    ESC.C2;1:          -> "    0"
    TC38  TC1002,1,6   select condition 6
    ESC.C1:            -> "    8"   busy
    ESC.C10:TB99 TB57,1,1 TB59,0,0 TB52,2 TB51,799.60 TB53,35.60 TB55,1 TB54,0,0 TB124,10192,50832 TB99
    ESC.C11:           -> "    0" then "    1" (polled about every 1.3 s while the cutter reads marks)

Meaning of the TB values is not confirmed yet (need the CM3 reg-mark settings
used for this capture). The capture stops while ESC.C11 still answers 1, before
the cut data, so the after-marks part is still unknown.

## Capture 3.pcapng (2026-11-13): condition edits + a full reg-mark job

Condition edits (sent by CM3 as soon as a value is changed, stored on the cutter):

    TC1002,3,<cond>,<speed mm/s>    e.g. TC1002,3,5,440 = 44 cm/s
    TC1002,4,<cond>,<force>
    TC1002,5,<cond>,<accel>
    (offset: field not seen yet)

Reg-mark job, in order (each line its own connection unless noted):

    ESC.C2;1:                     -> 0
    ESC.C10: TB99 TB57,1,1 TB59,0,0 TB52,2 TB51,799.60 TB53,35.60 TB55,1 TB54,0,0 TB124,10192,50832 TB99
        TB52 = mark type 2, TB51 = mark length (799.60 = 0.787 in), TB53 = mark line width (35.60 = 0.035 in)?
        TB124 = distance between marks: x (feed) 10192 = 10.03 in, y (across) 50832 = 50.03 in
    poll ESC.C1: (8) + ESC.C11:   1 = reading, 6 = reading (next mark), 2 = marks read OK
    ESC.C10:
    job:  \-11462.00,-53190  TC38  TC1002,1,5  L0,0,0,0,0  B400  M/D/BZ...   (BZ = Bezier, coords relative to the marks)
    wait ESC.C1: = 0
    second layer: L0 TC38 TC1002,1,5 L0,0,0,0,0 B400 M.. D.. TB0
    wait ESC.C1: = 0
    L0  ESC.C11: (0)  ESC.C10:
    ESC.C10:M10192,0 SO0  ESC.C2;0:     feed past the marks

## Capture 4.pcapng (2026-11-18): Onyx, long job with middle marks

Onyx sends the whole job in one connection, comma separated, no ESC.v:/ETX:

    TC1007,4,5, TB99, TB57,1,1, TB59,101,101, TB50,0, TB51,508, TB52,2, TB53,20, TB54,0,0, TB55,1,
    TB26,114604,52303,0,19100, TB99, L0, &100,100,100, ^0,0, M/D ... , TB0

TB51 = mark length (508 = 0.5 in), TB53 = line width (20 = 0.02 in),
TB26,<X dist>,<Y dist>,0,<row interval> (steps, truncated): the cutter reads
the marks section by section while it cuts. No ESC.C10:/ESC.C11: polling.
Coordinates: X = (y − y0), Y = (x − x0) from the first mark of the list
(Creekside lists, units="hundredths_mm", with a rotation attribute).
Graphtec Cutter sends the same TB block in front of the job.
