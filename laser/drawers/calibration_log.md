# Noisebridge laser calibration

Machine: Kaitian CM1309, approximately 150 W CO₂, Ruida controller, driven by
LightBurn. The bed moves in Z. These measurements were made on 2026-06-16 and
2026-06-17; the conversion factor below is from one measurement and still needs
confirmation.

## Machine limits and focus

- Increasing controller Z raises the bed toward the head. The measured hard
  upper limit is Z 2999.9. Leave room below that limit for any per-pass rise.
- The head height is adjusted separately with a wingnut. Focus by placing a
  **7.4 mm spacer** on the material and lowering the head onto it, then remove
  the spacer. This sets the material surface at the current lens focus.
- At this focus setting the head-to-material gap is 7.4 mm. A rising bed closes
  that gap; check the planned rise, material, and hold-down clearance before
  cutting.
- Power is capped at **55%** by the Noisebridge tube-life rule. Cutting 8.4 mm
  plywood is beyond the machine's stated ~6 mm reliable depth.

## Z calibration

On 2026-06-16, controller Z moved from 2962.4 to 2999.9–3000.0 (37.5–37.6
commanded mm); the measured bed travel was 138.7 mm. This gives
`actual / commanded ≈ 3.69`. It is one measurement while moving up, so linearity,
backlash, and the opposite direction remain unverified. Earlier [scratch
notes](laser-notes) recorded about 3.45 from a different span; the repeat
measurement below should resolve the discrepancy.

To request a physical displacement `d`, use `d / 3.69` as the controller value.
For example, a physical −0.7 mm step corresponds to about −0.190 commanded mm.
The controller's minimum increment is 0.1 commanded mm, or about 0.37 physical
mm. Use exact 0.1 increments in LightBurn Z fields and generator TOMLs; finer
values are rounded unpredictably.

**The `z_per_pass` direction is reversed somewhere between LightBurn and the
bed.** Positive values lowered the bed in experiment 3; negative values raised
it and deepened focus in experiment 4. The cause is unknown. The tests used
negative values for upward movement; don't assume that sign applies to another
machine or controller setup.

Open checks:

- Repeat the travel measurement across a longer span and in both directions to
  check scale, linearity, and backlash.
- The Ruida vendor Z step length may be corrected with
  `new_step = old_step * actual / commanded`, but the manual says to change
  machine settings only when trained. Otherwise keep compensating in software.

## Focus measurement — 2026-06-17

On a flat offcut, the 7.4 mm spacer set the head at controller Z 2999.0. The
test began at Z 2997.5 and swept LightBurn focus offsets from 0 to 2.5 mm in
about 24 lines (25 mm/s, 12–15% power, one pass). The sharpest line was at
offset 1.5 commanded mm, or about 5.5 physical mm using the measured factor;
this landed at Z 2999.0, matching the spacer reference. See the [focus ladder
photo][focus-photo].

**Focus procedure:** use the 7.4 mm spacer on the material at controller Z
2999.0, lower the head onto it, tighten the wingnut, then remove the spacer.

## 8.4 mm plywood result

The three dated experiment writeups preserve each grid, handling result, and
photo reference: [experiment 3](8mm_plywood_3/README.md), [experiment
4](8mm_plywood_4/README.md), and [experiment 5](8mm_plywood_5/README.md).
Together they found positive `z_per_pass` lowered the bed, negative raised it,
and the selected recipe was 5 passes at 40% power and 20 mm/s with
`z_per_pass = −0.2`. Use **45%** for full-size parts to allow for warp and bed
position variation. Experiment 5 found 50% / 25 mm/s marginally cleaner and
faster if edge appearance or throughput matters more.

The honeycomb bed is ferromagnetic. Neodymium magnets clamp through 8.6 mm ply;
use them to flatten warp, keep them low, and check the LightBurn traversal
preview. Head clearance falls to about 4 mm as the bed rises, so a magnet in the
head path can damage the part. Put perimeter magnets outside the job bounds;
add an interior magnet only for a center bow where the preview shows clearance.
Printed comb-nub hold-downs are the fallback for a non-magnetic bed.

[focus-photo]: https://photos.google.com/share/AF1QipM1oj5Y8VAvqJsvA8Z6zUneTlEMUgcKar-bqDRTKQDyphouFGdHAoWeB8cUFRnJYA/photo/AF1QipPNwQbE3jtlAgbU3gnAqTB4VeKin-McRwmW8_Rq?key=eTV5a3d5cjF0bVhuX3QtcHZWR1g4X3o1eGplTXZ3
