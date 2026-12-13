"""Helpers for structural wrapper nodes in Tana exports."""

from tana.domain.nodes import Node

_WRAPPER_DOC_TYPES = {"workspace", "viewDef", "layout"}


def is_wrapper(node: Node) -> bool:
    """Return True when the node represents a structural wrapper."""
    return node.props.doc_type in _WRAPPER_DOC_TYPES
