# Material test grid generator

Generates per-cell laser cut settings from a TOML grid configuration. The
default output is a LightBurn `.lbrn2` project with a square for each parameter
combination. Ruida `.rd` output contains the cut squares and optional border,
without printed labels.

## Run

```bash
bb run //laser/material_test:grid_generator_bin -- \
  "$PWD/laser/material_test/example_config.toml" -o "$PWD/output.lbrn2"
```

Paths must be absolute because Bazel runs the binary from its runfiles
directory. The default output path uses the config path with the selected
format's extension. See [`example_config.toml`](example_config.toml) and
[`example_config_3d.toml`](example_config_3d.toml).

## Configuration

Required `[x]` and `[y]` axes define the inner columns and rows. Optional
`[cols]` and `[rows]` add outer axes, producing 3D or 4D sweeps of labeled
sub-grids. Axis parameters must be distinct. `[cut]` sets values held constant
unless an axis overrides them; `[geometry]`, `[labels]`, `[border]`,
`[text_layer]`, and `[font]` configure layout and annotation.

Axes can vary `power_pct`, `speed_mm_s`, `kerf_mm`, `z_offset_mm`,
`z_per_pass_mm`, or `num_passes`. `power_pct` sets both min and max power.
Each cell's square and layer use its effective values. Cells are ordered by
ascending `max_power * num_passes / speed`; ties retain grid order. LightBurn
uses layer 0 for text, then one layer per cell, with an enabled border last.

For LightBurn output, Z values are written directly to the output file. Their
physical movement and sign depend on machine calibration. On the Noisebridge
CM1309, commanded Z is scaled by about 3.69 and positive `z_per_pass` lowers
the bed; see the
[`calibration log`](../drawers/calibration_log.md) before choosing Z values.

## Ruida output limits

Select Ruida with `--fmt rd` (the output extension defaults to `.rd`). Its
current exporter supports only `power_pct` and `speed_mm_s` axes, zero kerf,
and the default values for pass count and Z settings on every layer, including
the optional border. Unsupported settings are rejected. Ruida permits up to
128 layers; LightBurn output permits up to 30.
