"""Interact with the Chrome settings page on the real remote desktop."""

from playwright.sync_api import Locator, Page

from devinfra.testing.undeclared_outputs import undeclared_outputs_dir


def allow_scripts(desktop: Page, name: str) -> Locator:
    permission = desktop.get_by_role("group", name=f"{name} script permission")
    permission.get_by_role("button", name="Open extension settings").click()
    viewer = desktop.get_by_role("region", name="Shared desktop")
    canvas = viewer.locator("canvas")
    canvas.wait_for()
    # Real Chrome settings on the pinned 1280x800 X display. noVNC scales
    # the framebuffer to the viewer. Wait for the gray toggle to render.
    try:
        desktop.wait_for_function(
            """() => {
              const canvas = document.querySelector("canvas");
              if (!canvas) return false;
              const ctx = canvas.getContext("2d");
              const [r, g, b] = ctx.getImageData(974, 646, 1, 1).data;
              return r > 60 && r < 180 && Math.abs(r-g) < 15 && Math.abs(g-b) < 15
                && ctx.getImageData(952, 646, 1, 1).data[0] > 230;
            }""",
            timeout=10000,
        )
    finally:
        canvas.screenshot(path=undeclared_outputs_dir() / f"{name}-extension.png")
    box = canvas.bounding_box()
    assert box is not None
    canvas.click(position={"x": box["width"] * 980 / 1280, "y": box["height"] * 646 / 800})
    return viewer
