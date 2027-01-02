"""Grid configuration models (TOML schema) for the material test grid generator."""

from __future__ import annotations

from enum import StrEnum

from pydantic import BaseModel, ConfigDict, model_validator

from laser.lightburn.lbrn2_writer import CutSetting


class CutParam(StrEnum):
    """Named laser cut parameters that can be scanned or held constant."""

    POWER_PCT = "power_pct"  # sets both min_power and max_power simultaneously
    SPEED_MM_S = "speed_mm_s"
    KERF_MM = "kerf_mm"
    Z_OFFSET_MM = "z_offset_mm"
    Z_PER_PASS_MM = "z_per_pass_mm"
    NUM_PASSES = "num_passes"


class AxisConfig(BaseModel):
    """Configuration for one grid axis (X or Y)."""

    model_config = ConfigDict(extra="forbid")

    param: CutParam
    values: list[float]
    label: str | None = None  # None = auto-generate from param name + unit; "" = no label
    show_labels: bool = True


class CutConfig(BaseModel):
    """Laser cut parameters held constant across the entire grid.

    The x/y axis parameters override their respective entries here for each cell.

    Use 'power_pct' to set both power_min_pct and power_max_pct simultaneously.
    """

    model_config = ConfigDict(extra="forbid")

    power_pct: float | None = None  # shorthand: sets both power_min_pct and power_max_pct
    power_min_pct: float = 80.0
    power_max_pct: float = 80.0
    speed_mm_s: float = 100.0
    kerf_mm: float = 0.0
    z_offset_mm: float = 0.0
    z_per_pass_mm: float = 0.0  # Z step per pass (negative = deeper)
    num_passes: int = 1

    @model_validator(mode="after")
    def apply_power_shorthand(self) -> CutConfig:
        if self.power_pct is not None:
            self.power_min_pct = self.power_pct
            self.power_max_pct = self.power_pct
        return self

    def to_cut_setting(self, index: int, name: str) -> CutSetting:
        return CutSetting(
            index=index,
            name=name,
            min_power=self.power_min_pct,
            max_power=self.power_max_pct,
            speed=self.speed_mm_s,
            kerf=self.kerf_mm,
            z_offset=self.z_offset_mm,
            z_per_pass=self.z_per_pass_mm,
            num_passes=self.num_passes,
        )


class GeometryConfig(BaseModel):
    """Physical dimensions of the test grid cells."""

    model_config = ConfigDict(extra="forbid")

    cell_size_mm: float = 15.0  # square side length
    gap_mm: float = 8.0  # gap between adjacent cells
    subgrid_gap_mm: float = 20.0  # gap between sub-grids (3D/4D sweeps)


class CellContent(StrEnum):
    """What to show inside each grid cell."""

    NOTHING = "nothing"  # no in-cell text
    VALUES = "values"  # parameter values without units (e.g. "25")
    VALUES_WITH_UNITS = "values_with_units"  # parameter values with units (e.g. "25%")


class LabelsConfig(BaseModel):
    """Text label configuration for the grid."""

    model_config = ConfigDict(extra="forbid")

    cell_text: CellContent = CellContent.NOTHING
    cell_text_gap_mm: float = 0.3  # vertical gap between the two in-cell text lines
    show_legend: bool = False  # show a legend cell explaining in-cell text lines


class BorderConfig(BaseModel):
    """Optional border rectangle drawn around the entire grid."""

    model_config = ConfigDict(extra="forbid")

    enabled: bool = False
    padding_mm: float = 3.0  # outside the grid cells
    power_pct: float = 10.0
    speed_mm_s: float = 200.0
    num_passes: int = 1


class TextLayerConfig(BaseModel):
    """Cut settings for the text label layer (layer 0)."""

    model_config = ConfigDict(extra="forbid")

    power_pct: float = 15.0
    speed_mm_s: float = 200.0


class FontConfig(BaseModel):
    """Font and text size configuration."""

    model_config = ConfigDict(extra="forbid")

    name: str = "Arial"
    h_title_mm: float = 10.0  # title text height
    h_subtitle_mm: float = 7.0
    h_label_mm: float = 6.0  # axis label
    h_value_mm: float = 5.0  # axis value labels
    h_cell_mm: float = 4.0  # in-cell parameter text


class GridConfig(BaseModel):
    """Root configuration for the material test grid.

    Corresponds to a single TOML config file.
    """

    model_config = ConfigDict(extra="forbid")

    title: str = ""
    subtitle: str = ""  # extra text prepended to the auto-generated subtitle
    auto_subtitle: bool = True  # append constant-param summary to subtitle

    x: AxisConfig
    y: AxisConfig
    cols: AxisConfig | None = None  # outer column axis (3D sweep)
    rows: AxisConfig | None = None  # outer row axis (4D sweep)
    cut: CutConfig = CutConfig()
    geometry: GeometryConfig = GeometryConfig()
    labels: LabelsConfig = LabelsConfig()
    border: BorderConfig = BorderConfig()
    text_layer: TextLayerConfig = TextLayerConfig()
    font: FontConfig = FontConfig()

    @property
    def axes(self) -> dict[str, AxisConfig]:
        axes = {"x": self.x, "y": self.y}
        if self.cols is not None:
            axes["cols"] = self.cols
        if self.rows is not None:
            axes["rows"] = self.rows
        return axes

    @property
    def outer_cols(self) -> int:
        return len(self.cols.values) if self.cols is not None else 1

    @property
    def outer_rows(self) -> int:
        return len(self.rows.values) if self.rows is not None else 1

    @property
    def cell_count(self) -> int:
        return len(self.x.values) * len(self.y.values) * self.outer_cols * self.outer_rows

    @property
    def stride(self) -> float:
        return self.geometry.cell_size_mm + self.geometry.gap_mm

    @property
    def subgrid_width(self) -> float:
        return len(self.x.values) * self.stride - self.geometry.gap_mm

    @property
    def subgrid_height(self) -> float:
        return len(self.y.values) * self.stride - self.geometry.gap_mm

    @model_validator(mode="after")
    def validate_axes(self) -> GridConfig:
        seen: dict[CutParam, str] = {}
        for name, axis in self.axes.items():
            param = axis.param
            if param in seen:
                raise ValueError(f"{name}.param and {seen[param]}.param must be different; both are {param!r}")
            seen[param] = name
        return self
