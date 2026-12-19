"""Actor-tree layout evidence for GNOME Shell render tests: a JSON dump and a drawn overlay."""

import re
from collections.abc import Iterator

from PIL import Image, ImageDraw
from pydantic import BaseModel, ConfigDict
from pydantic.alias_generators import to_camel


class ActorNode(BaseModel):
    """One actor from the shell-side `actorTree` walk, in screen pixels."""

    model_config = ConfigDict(alias_generator=to_camel)

    type: str
    name: str
    style_class: str
    text: str
    line_count: int
    visible: bool
    x: int
    y: int
    width: int
    height: int
    preferred_width: tuple[int, int]
    children: list[ActorNode]

    def walk(self) -> Iterator[ActorNode]:
        yield self
        for child in self.children:
            yield from child.walk()

    def with_style_class(self, name: str) -> list[ActorNode]:
        return [node for node in self.walk() if name in node.style_class.split()]

    def named(self, name: str) -> ActorNode:
        """The one actor the extension gave this `actor.set_name` name."""
        (node,) = (node for node in self.walk() if node.name == name)
        return node

    def named_matching(self, pattern: str) -> list[ActorNode]:
        """Named actors whose full name matches the regular expression, in tree order."""
        return [node for node in self.walk() if node.name and re.fullmatch(pattern, node.name)]

    def label_texts(self) -> list[str]:
        """Text of every label under this actor (itself included), in tree order."""
        return [node.text for node in self.walk() if node.type == "St_Label"]


_OUTLINES = (
    ("quota-bar-track", (255, 40, 40)),
    ("quota-bar-fill", (40, 120, 255)),
    ("quota-popup-bar-item", (40, 200, 80)),
)


def draw_layout_overlay(screenshot: Image.Image, tree: ActorNode) -> Image.Image:
    """Outline visible actors on a copy of the screenshot.

    Meter tracks are red, fills blue and quota rows green; every other actor is a faint grey box.
    Each meter is labelled `allocated width / [minimum, natural] width request`.
    """
    image = screenshot.convert("RGB")
    draw = ImageDraw.Draw(image)
    for node in tree.walk():
        if not node.visible or node.width <= 0 or node.height <= 0:
            continue
        box = (node.x, node.y, node.x + node.width - 1, node.y + node.height - 1)
        colour = next((colour for name, colour in _OUTLINES if name in node.style_class.split()), (150, 150, 150))
        draw.rectangle(box, outline=colour)
        if "quota-bar-track" in node.style_class.split() or "quota-bar-fill" in node.style_class.split():
            draw.text((node.x, node.y - 11), f"{node.width} / {list(node.preferred_width)}", fill=colour)
    return image
