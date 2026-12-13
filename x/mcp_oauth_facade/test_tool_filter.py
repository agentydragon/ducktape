import pytest_bazel

from x.mcp_oauth_facade.tool_filter import ToolFilter

_READ_ONLY = ToolFilter(allow={"search_nodes", "read_node"})


def test_admits_allowlist_is_default_deny() -> None:
    assert _READ_ONLY.admits("read_node")
    assert _READ_ONLY.admits("search_nodes")
    assert not _READ_ONLY.admits("trash_node")
    assert not _READ_ONLY.admits("get_or_create_calendar_node")


def test_admits_deny_subtracts_from_open_gate() -> None:
    policy = ToolFilter(deny={"trash_node"})
    assert not policy.admits("trash_node")
    assert policy.admits("list_tags")


def test_admits_deny_overrides_allow() -> None:
    policy = ToolFilter(allow={"read_node", "read_secret"}, deny={"read_secret"})
    assert policy.admits("read_node")
    assert not policy.admits("read_secret")


def test_admits_requires_an_exact_name() -> None:
    # Names match exactly — not as prefixes or substrings.
    assert not ToolFilter(allow={"read"}).admits("read_node")


def test_empty_policy_admits_everything() -> None:
    assert ToolFilter().admits("trash_node")


if __name__ == "__main__":
    pytest_bazel.main()
