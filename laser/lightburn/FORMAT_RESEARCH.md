# LightBurn `.lbrn2` format notes

LightBurn has not published a complete `.lbrn2` schema. The writer emits the
subset listed below; the exported fixtures in [`ground_truth/`](ground_truth/)
record behavior checked by opening generated files in LightBurn and exporting
them as SVG. The writer is in [`lbrn2_writer.py`](lbrn2_writer.py).

## Research sources

- [LightBurn forum: LBRN2 File Documentation](https://forum.lightburnsoftware.com/t/lbrn2-file-documentation/52174)
- [LightBurn forum: LBRN or LBRN2 XML file documentation](https://forum.lightburnsoftware.com/t/lbrn-or-lbrn2-xml-file-docuumentation/42317)
- [nuCarve: LBRN vs. LBRN2 file formats](https://nucarve.com/lightburn-file-format-lbrn-lbrn2/)
- [nuCarve: documenting shapes](https://nucarve.com/lightburn-file-format-whats-in-a-shape/)
- [lightburn-tester](https://github.com/MarcinZukowski/lightburn-tester)
- [lbrn2-to-svg](https://github.com/jlucaso1/lbrn2-to-svg)
- [makerspace-gt LightBurn settings](https://github.com/makerspace-gt/lightburn-settings)

## Emitted project and layers

The writer sets `FormatVersion="1"` and `AppVersion="1.6.00"`. Each shape's
`CutIndex` refers to a `<CutSetting>` index. `LightBurnProject` rejects more
than 30 cut settings; sublayers belong to a setting and do not count toward
that limit. The material-grid generator uses layer 0 for labels, one layer per
cell, and an optional final border layer.

The machine-specific `MirrorX` and `MirrorY` root attributes affect output
orientation. Check the matching exported fixture when changing transforms or
mirror flags; do not infer machine orientation from an SVG's inverted Y axis.

## Coordinates and supported shapes

`XForm` contains six values, `a b c d tx ty`, for the transform
`x' = a*x + c*y + tx`, `y' = b*x + d*y + ty`. LightBurn coordinates are
millimetres, with X right and Y up. A rectangle's translation is its centre;
a text shape's translation is its anchor, interpreted with `Ah` and `Av`.
The ground-truth fixtures cover coordinates, transforms, anchors, and mirror
flags.

The writer supports only `Rect` and `Text` shapes:

- `Rect` writes `W`, `H`, `Cr`, `CutIndex`, and `XForm`.
- `Text` writes `Str`, `Font`, `H`, `LS`, `LnS`, `Ah`, `Av`, `Weld`,
  `CutIndex`, and `XForm`. `H` is the text height in millimetres. `Font` uses
  Qt's comma-separated font descriptor; the examples use Arial or a configured
  local font.

Path and bitmap shapes are not supported. The older research notes about their
`.lbrn` and `.lbrn2` encodings were removed because the writer does not emit
them.

## Cut settings

`CutSetting` writes layer mode, index/name, power, speed, kerf, Z offset,
passes, output flags, and LightBurn boilerplate fields. `SubLayer` can override
power and speed for an additional pass on the same shapes. The writer emits
the complete setting from Python defaults so generated files open cleanly;
see `CutSetting.to_element()` for the exact field list.

Z values are written as configured. Their physical effect depends on the
machine's calibration and direction settings. For the Noisebridge CM1309
measurements, including the unresolved cause of the reversed `z_per_pass`
sign, see [`../drawers/calibration_log.md`](../drawers/calibration_log.md).
