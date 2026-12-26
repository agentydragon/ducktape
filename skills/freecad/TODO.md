# FreeCAD follow-ups

## Drawings

- Decide how [page export](examples/export_page.py) should handle multiple
  TechDraw pages. It takes the first. If exactly one is required, consider
  `more_itertools.one()` and include it in the FreeCAD environment.
- Anchor annotations to view geometry. Check TechDraw leaders and balloons.
- Check rotated dimension-block `TEXT` in the [DXF renderer](examples/render_dxf.py)
  before rotating vertical labels 90°. Keep the horizontal offset until then.
- Style DXF layers so walls render heavier than furniture. Compare SVG as
  the PNG source if DXF font discovery remains a problem.

## 3D

- Evaluate the Render workbench with POV-Ray or LuxRender.
- Add a positioned multi-part assembly example.
