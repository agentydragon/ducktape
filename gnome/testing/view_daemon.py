"""Check the desktop service against the interface used by its packaged GNOME client."""

import os
from pathlib import Path
from typing import Any, cast
from zipfile import ZipFile

from dbus_fast import Variant
from dbus_fast.aio import MessageBus
from dbus_fast.introspection import Interface, Node
from dbus_fast.service import ServiceInterface


def _members(interface: Interface) -> set[str]:
    # D-Bus matches members by name and signature. Argument labels and member order are local.
    return (
        {f"method {m.name}({m.in_signature}) -> {m.out_signature}" for m in interface.methods}
        | {f"property {p.name}: {p.signature} ({p.access.value})" for p in interface.properties}
        | {f"signal {s.name}({s.signature})" for s in interface.signals}
    )


def assert_daemon_interface(service: ServiceInterface, runfiles_root: Path) -> None:
    with ZipFile(runfiles_root / os.environ["GNOME_EXTENSION_ZIP"]) as archive:
        clients = (
            interface
            for path in ("dbus/quota.xml", "dbus/spend.xml", "dbus/session.xml")
            for interface in Node.parse(archive.read(path).decode()).interfaces
        )
        (client,) = (interface for interface in clients if interface.name == service.name)
    server = service.introspect()
    actual, expected = _members(server), _members(client)
    assert actual == expected, f"{server.name} daemon only {actual - expected}, extension only {expected - actual}"


class ViewSignals:
    """Record dbus-fast's outgoing messages without a session bus."""

    def __init__(self, service: ServiceInterface) -> None:
        self.views: list[str] = []
        self.properties: list[dict[str, Variant]] = []
        # dbus-fast's private bus hook builds handlers for incoming calls, which these tests never dispatch.
        ServiceInterface._add_bus(service, cast(MessageBus, self), lambda *_: lambda *_: None)

    def _interface_signal_notify(
        self, service: ServiceInterface, interface: str, member: str, signature: str, body: list[Any], *_fds: object
    ) -> None:
        if member == "ViewChanged":
            assert (interface, signature) == (service.name, "s")
            (view,) = body
            self.views.append(view)
        elif member == "PropertiesChanged":
            assert (interface, signature) == ("org.freedesktop.DBus.Properties", "sa{sv}as")
            name, changed, invalidated = body
            assert name == service.name
            assert not invalidated
            self.properties.append(changed)
