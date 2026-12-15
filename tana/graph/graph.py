from __future__ import annotations

from collections import defaultdict
from collections.abc import ItemsView, Iterable, Iterator, Mapping, ValuesView
from typing import Any, Self

from tana.domain.nodes import MIN_TUPLE_CHILDREN, Node
from tana.domain.system_nodes import LANGUAGE_KEY_ID, SUPERTAG_KEY_ID
from tana.domain.types import NodeId
from tana.graph.wrappers import is_wrapper


class TanaGraph(Mapping[NodeId, Node]):
    """In-memory graph representing a Tana workspace export."""

    def __init__(self, nodes: Iterable[Node]):
        self._nodes = {node.id: node for node in nodes}
        self._supertag_index: dict[NodeId, list[str]] = {}
        self._build_supertag_index()

    def __getitem__(self, node_id: NodeId) -> Node:
        return self._nodes[node_id]

    def __iter__(self) -> Iterator[NodeId]:
        return iter(self._nodes)

    def __len__(self) -> int:
        return len(self._nodes)

    def values(self) -> ValuesView[Node]:
        return self._nodes.values()

    def items(self) -> ItemsView[NodeId, Node]:
        return self._nodes.items()

    def child_nodes(self, node: Node) -> list[Node]:
        """Return child nodes for a given node."""
        return [child for child_id in node.children if (child := self.get(child_id)) is not None]

    def get_supertags(self, node_id: NodeId) -> list[str]:
        return self._supertag_index.get(node_id, [])

    def has_supertag(self, node_id: NodeId, tag: str) -> bool:
        return tag in self._supertag_index.get(node_id, [])

    def get_language(self, node: Node) -> str:
        """Extract programming language from a code block node."""
        for child in self.child_nodes(node):
            if child.is_tuple and len(child.children) >= MIN_TUPLE_CHILDREN:
                key_id = child.children[0]
                if key_id == LANGUAGE_KEY_ID:
                    val_nodes = self.child_nodes(child)
                    if len(val_nodes) >= 2 and val_nodes[1].name:
                        return val_nodes[1].name
                    return ""
        return ""

    @classmethod
    def from_documents(cls, documents: Iterable[dict[str, Any]]) -> Self:
        """Build a graph from raw JSON documents."""

        return cls(map(Node.model_validate, documents))

    def _build_supertag_index(self) -> None:
        idx: defaultdict[NodeId, list[str]] = defaultdict(list)

        def _add(node_id: NodeId, tags: list[str]) -> None:
            for tag in tags:
                if tag and tag not in idx[node_id]:
                    idx[node_id].append(tag)

        for node in self._nodes.values():
            if not (
                node.is_tuple
                and len(node.children) >= MIN_TUPLE_CHILDREN
                and node.props.owner_id
                and (key_node := self.get(node.children[0]))
                and key_node.id == SUPERTAG_KEY_ID
            ):
                continue
            for value_node in self.child_nodes(node)[1:]:
                if value_node.name:
                    idx[node.props.owner_id].append(value_node.name)

        for node in self._nodes.values():
            if node.props.meta_node_id:
                _add(node.id, list(idx[node.props.meta_node_id]))

        for wrapper in self._nodes.values():
            if is_wrapper(wrapper):
                for child_id in wrapper.children:
                    _add(child_id, list(idx[wrapper.id]))

        self._supertag_index = dict(idx)
