from __future__ import annotations

from collections.abc import Mapping

from pydantic import BaseModel, ConfigDict, Field
from pydantic.alias_generators import to_camel

from tana.domain.types import NodeId


class Props(BaseModel):
    """Metadata associated with a Tana node."""

    model_config = ConfigDict(extra="forbid", frozen=True, alias_generator=lambda name: "_" + to_camel(name))

    created: int | None = Field(alias="created", default=None)
    name: str | None = Field(alias="name", default=None)
    content: str | None = Field(alias="content", default=None)
    description: str | None = Field(alias="description", default=None)
    doc_type: str | None = None
    owner_id: NodeId | None = None
    meta_node_id: NodeId | None = None
    source_id: NodeId | None = None
    done: int | None = Field(alias="_done", default=None)
    is_done: bool | None = Field(alias="done", default=None)
    flags: int | None = None
    image_width: int | None = None
    image_height: int | None = None
    published: int | None = None
    view: str | None = None
    edit_mode: bool | None = None
    search_context_node: str | None = Field(alias="searchContextNode", default=None)
    url: str | None = None
    code_language: str | None = None
    streaming: str | None = None
    refs: list[str] | None = Field(alias="refs", default=None)
    banner_id: NodeId | None = None
    is_banner: bool | None = None
    banner_for: NodeId | None = None

    @property
    def is_trash(self) -> bool:
        return bool(self.owner_id and self.owner_id.endswith("_TRASH"))


class BaseNode(BaseModel):
    """Common base model for all Tana nodes."""

    model_config = ConfigDict(extra="allow", frozen=True, alias_generator=to_camel)

    id: NodeId
    props: Props
    children: list[NodeId] = Field(default_factory=list)
    modified_ts: list[int] | None = None
    touch_counts: list[int] | None = None
    association_map: Mapping[NodeId, NodeId] | None = None

    @property
    def name(self) -> str | None:
        return self.props.name

    @property
    def is_trash(self) -> bool:
        return self.props.is_trash


# A tuple's first child is its key; a tuple with fewer children has no value.
MIN_TUPLE_CHILDREN = 2


class TupleNode(BaseNode):
    """Node representing a tuple (key/value pairs)."""


class TagDefNode(BaseNode):
    """Node representing a tag definition."""


class VisualNode(BaseNode):
    """Node representing visual content (images).

    Use tana.query.nodes.get_image_url(node) to extract image URLs.
    """


class CodeBlockNode(BaseNode):
    """Node representing a code block."""


class UnknownNode(BaseNode):
    """Fallback node type when _docType is not recognised."""


DOC_CLASS: Mapping[str | None, type[BaseNode]] = {
    "tuple": TupleNode,
    "tagDef": TagDefNode,
    "visual": VisualNode,
    "codeblock": CodeBlockNode,
    None: UnknownNode,
}
