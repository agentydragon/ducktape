"""Headless GNOME session mechanics shared by extension render tests."""

import ast
import json
import os
import re
import shlex
import tempfile
import time
import xml.etree.ElementTree as ET
from collections.abc import Callable, Iterator, Mapping
from contextlib import contextmanager
from dataclasses import dataclass
from functools import partial
from io import BytesIO
from pathlib import Path
from typing import cast

from docker.models.containers import Container, ExecResult
from PIL import Image
from python.runfiles import Runfiles
from testcontainers.core.container import DockerContainer

from devinfra.testing.output_writer import BoundTestOutputs
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from gnome.testing.layout import ActorNode, draw_layout_overlay

_HIDE_CLOCK = "hide-clock@test.invalid"
_EXTENSIONS_DIR = Path("/usr/share/gnome-shell/extensions")


def layout_debug_enabled() -> bool:
    """Whether `GNOME_LAYOUT_DEBUG=1` asks captures to publish their actor tree and layout overlay."""
    return os.environ.get("GNOME_LAYOUT_DEBUG") == "1"


def exec_output(result: ExecResult) -> tuple[bytes, bytes]:
    stdout, stderr = cast(tuple[bytes | None, bytes | None], result.output)
    return stdout or b"", stderr or b""


def wait_until(check: Callable[[], bool], description: str, *, timeout: float = 15) -> None:
    deadline = time.monotonic() + timeout
    while True:
        if check():
            return
        if time.monotonic() >= deadline:
            raise TimeoutError(description)
        # Bounded polling interval, not a guess at how long the operation needs.
        time.sleep(0.2)


def _control_name(xml: Path) -> str:
    (interface,) = ET.parse(xml).findall("interface")
    return interface.attrib["name"]


def _control_args(name: str, address: str | None) -> str:
    # Test controls use their interface name as the bus name and its components as the object path.
    bus = ["--address", address] if address is not None else ["--session"]
    return shlex.join([*bus, "--dest", name, "--object-path", "/" + name.replace(".", "/")])


class GnomeSession:
    def __init__(
        self,
        container: Container,
        *,
        screenshot_dir: Path,
        extension: str,
        destination: str,
        shell_interface: str,
        fake_destination: str,
    ) -> None:
        self.container = container
        self.screenshot_dir = screenshot_dir
        self.extension = extension
        self.destination = destination
        self.shell_interface = shell_interface
        self.fake_destination = fake_destination

    def exec(self, command: str, *, detach: bool = False) -> ExecResult:
        return self.container.exec_run(
            [
                "bash",
                "-c",
                'set -euo pipefail; source /tmp/dbus.env; export DBUS_SYSTEM_BUS_ADDRESS="$DBUS_SESSION_BUS_ADDRESS"; export DISPLAY=:99; '
                + command,
            ],
            demux=True,
            detach=detach,
        )

    def boot(self) -> None:
        self.container.exec_run(["/usr/local/bin/boot.sh"], detach=True)
        wait_until(
            lambda: self.container.exec_run(["test", "-f", "/tmp/boot.ready"]).exit_code == 0,
            timeout=30,
            description="container boot.sh never produced /tmp/boot.ready",
        )

    def start(self, *, environment: Mapping[str, str]) -> None:
        # Read final menu geometry after paint, even when toggling submenus.
        self.gsettings("set", "org.gnome.desktop.interface", "enable-animations", "false")
        # The privileged-session notification can cover the preferences window.
        self.gsettings("set", "org.gnome.desktop.notifications", "show-banners", "false")
        exports = " ".join(f"{key}={shlex.quote(value)}" for key, value in environment.items())
        self.exec(
            "gsettings set org.gnome.shell disable-user-extensions false; "
            f"gsettings set org.gnome.shell enabled-extensions {shlex.quote(str([_HIDE_CLOCK, self.extension]))}; "
            f"{('export ' + exports + '; ') if exports else ''}nohup gnome-shell --x11 >/tmp/shell.log 2>&1 &",
            detach=True,
        )
        wait_until(
            lambda: (
                self.exec("gdbus introspect --session --dest org.gnome.Shell --object-path /org/gnome/Shell").exit_code
                == 0
            ),
            timeout=60,
            description="gnome-shell never owned its bus name",
        )

        def enabled(extension: str) -> bool:
            result = self.exec(
                "gdbus call --session --dest org.gnome.Shell --object-path /org/gnome/Shell "
                f"--method org.gnome.Shell.Extensions.GetExtensionInfo {shlex.quote(extension)}"
            )
            stdout, _ = exec_output(result)
            return result.exit_code == 0 and b"'state': <1.0>" in stdout

        for extension in (_HIDE_CLOCK, self.extension):
            wait_until(
                partial(enabled, extension), timeout=10, description=f"extension {extension} never reached ENABLED"
            )
        wait_until(
            lambda: self.control_available(self.destination),
            timeout=10,
            description=f"test D-Bus interface {self.destination} was not exported",
        )

    def gsettings(self, *args: str) -> str:
        schema_dir = _EXTENSIONS_DIR / self.extension / "schemas"
        command = shlex.join(["gsettings", "--schemadir", str(schema_dir), *args])
        result = self.exec(command)
        if result.exit_code != 0:
            raise RuntimeError(f"{command} failed: {exec_output(result)}")
        return exec_output(result)[0].decode().strip()

    @contextmanager
    def override_gsettings(self, schema: str) -> Iterator[Callable[[str, str], None]]:
        """Temporarily set keys, restoring their previous values even on failure."""
        previous: dict[str, str] = {}

        def set_value(key: str, value: str) -> None:
            if key not in previous:
                previous[key] = self.gsettings("get", schema, key)
            self.gsettings("set", schema, key, value)

        try:
            yield set_value
        finally:
            for key, value in reversed(list(previous.items())):
                self.gsettings("set", schema, key, value)

    def control_available(self, destination: str, *, address: str | None = None) -> bool:
        return bool(self.exec(f"gdbus introspect {_control_args(destination, address)}").exit_code == 0)

    def dbus_call(self, destination: str, method: str, *args: str, interface: str, address: str | None = None) -> bytes:
        # gdbus replaces non-ASCII text with '?' in the container's default C locale.
        result = self.exec(
            f"LC_ALL=C.UTF-8 gdbus call {_control_args(destination, address)} --timeout 10 "
            + shlex.join(["--method", interface + "." + method, *args])
        )
        stdout, stderr = exec_output(result)
        if result.exit_code != 0:
            raise RuntimeError(f"{interface}.{method} failed: {(stdout + stderr).decode(errors='replace')}")
        return stdout

    def call(self, method: str, *args: str) -> bytes:
        """Call the extension's own test interface."""
        return self.dbus_call(self.destination, method, *args, interface=self.destination)

    def shell_call(self, method: str, *args: str) -> bytes:
        """Call the menu controls every extension shares (`gnome/dbus/shell-test-common.xml`)."""
        return self.dbus_call(self.destination, method, *args, interface=self.shell_interface)

    def reload(self, fixture_path: str) -> None:
        self.shell_call("Reload", fixture_path)
        self.wait_for_paint()

    def daemon_owner(self) -> str:
        return string_reply(self.shell_call("GetDaemonOwner"))

    def set_submenu_open(self, name: str, open_: bool) -> bool:
        """Open or close the named submenu item and return whether it is open (a hidden item stays closed)."""
        return bool_reply(self.shell_call("SetSubmenuOpen", name, str(open_).lower()))

    def submenu_open(self, name: str) -> bool:
        return bool_reply(self.shell_call("GetSubmenuOpen", name))

    def wait_for_paint(self) -> None:
        self.shell_call("WaitForPaint")

    def open_menu(self) -> tuple[int, int, int, int]:
        self.shell_call("OpenMenu")
        self.wait_for_paint()
        # Opening a submenu can queue another layout during the first paint.
        previous = self.menu_geometry()
        deadline = time.monotonic() + 15
        while True:
            self.wait_for_paint()
            current = self.menu_geometry()
            if current == previous:
                return current
            if time.monotonic() >= deadline:
                raise TimeoutError(f"Menu geometry did not settle across paints: {previous} -> {current}")
            previous = current

    def menu_geometry(self) -> tuple[int, int, int, int]:
        output = self.shell_call("GetMenuGeometry")
        match = re.search(rb"\((-?\d+),\s*(-?\d+),\s*(-?\d+),\s*(-?\d+)\)", output)
        if match is None:
            raise RuntimeError(f"GetMenuGeometry returned unparseable output: {output!r}")
        geometry = (int(match[1]), int(match[2]), int(match[3]), int(match[4]))
        if geometry[2] <= 0 or geometry[3] <= 0:
            raise AssertionError(f"GetMenuGeometry returned non-positive dimensions after paint: {geometry}")
        return geometry

    def actor_tree(self) -> ActorNode:
        return ActorNode.model_validate_json(string_reply(self.shell_call("GetActorTree")))

    def close_menu(self) -> None:
        self.shell_call("CloseMenu")

    def screenshot(self) -> bytes:
        self.wait_for_paint()
        with tempfile.NamedTemporaryFile(dir=self.screenshot_dir, suffix=".png") as output:
            path = Path(output.name)
            path.chmod(0o666)
            result = self.exec(f"scrot --display :99 --overwrite {shlex.quote(f'/out/{path.name}')}")
            if result.exit_code != 0:
                raise RuntimeError(f"scrot failed: {exec_output(result)}")
            return path.read_bytes()

    def log(self) -> bytes:
        stdout, stderr = exec_output(self.container.exec_run(["cat", "/tmp/shell.log"], demux=True))
        return stdout + stderr

    def save_log(self, path: Path) -> None:
        path.write_bytes(self.log())


@contextmanager
def gnome_session(
    image: str,
    *,
    extension_dir: Path,
    fixture_dir: Path,
    fake_daemon_script: Path,
    screenshot_dir: Path,
    environment: Mapping[str, str],
    display_size: tuple[int, int] = (1920, 500),
    activate_display: bool = False,
    before_start: Callable[[GnomeSession], None] | None = None,
) -> Iterator[GnomeSession]:
    screenshot_dir.chmod(0o777)  # GNOME writes screenshots as a different uid.
    container = DockerContainer(image)
    container.with_env("RENDER_WIDTH", str(display_size[0]))
    container.with_env("RENDER_HEIGHT", str(display_size[1]))
    # The clock belongs to the shell, so hide it independently of the packaged extension under test.
    clock_dir = Runfiles.CreateOrRaise().root() / "ducktape/gnome/testing/hide_clock"
    for filename in ("metadata.json", "extension.js"):
        container.with_volume_mapping(str(clock_dir / filename), str(_EXTENSIONS_DIR / _HIDE_CLOCK / filename), "ro")
    extension = json.loads((extension_dir / "metadata.json").read_text())["uuid"]
    if not re.fullmatch(r"[A-Za-z0-9._-]+@[A-Za-z0-9.-]+", extension):
        raise ValueError(f"Invalid GNOME extension UUID: {extension!r}")
    install_dir = _EXTENSIONS_DIR / extension
    has_schemas = (extension_dir / "schemas").is_dir()
    container.with_volume_mapping(str(extension_dir), str(install_dir), "rw" if has_schemas else "ro")
    container.with_volume_mapping(str(fixture_dir), "/fixtures", "ro")
    container.with_volume_mapping(str(fake_daemon_script), "/fake-daemon.js", "ro")
    fake_control = fake_daemon_script.parent / "dbus/fake-control.xml"
    container.with_volume_mapping(str(fake_control), "/dbus/fake-control.xml", "ro")
    container.with_volume_mapping(str(extension_dir / "dbus.js"), "/dbus.js", "ro")
    container.with_volume_mapping(str(extension_dir / "dbus/daemon.xml"), "/dbus/daemon.xml", "ro")
    container.with_volume_mapping(
        str(Runfiles.CreateOrRaise().root() / "ducktape/gnome/testing/fake-daemon.js"), "/gnome-fake-daemon.js", "ro"
    )
    container.with_volume_mapping(str(screenshot_dir), "/out", "rw")
    with container:
        session = GnomeSession(
            container.get_wrapped_container(),
            screenshot_dir=screenshot_dir,
            extension=extension,
            destination=_control_name(extension_dir / "dbus/shell-test.xml"),
            shell_interface=_control_name(extension_dir / "dbus/shell-test-common.xml"),
            fake_destination=_control_name(fake_control),
        )
        failure: BaseException | None = None
        try:
            session.boot()
            if activate_display:
                result = session.exec("dbus-update-activation-environment DISPLAY DBUS_SESSION_BUS_ADDRESS")
                if result.exit_code != 0:
                    raise RuntimeError(f"Could not set D-Bus activation environment: {exec_output(result)}")
            if has_schemas:
                result = session.container.exec_run(["glib-compile-schemas", str(install_dir / "schemas")], demux=True)
                if result.exit_code != 0:
                    raise RuntimeError(f"Extension schema compilation failed: {exec_output(result)}")
            if before_start is not None:
                before_start(session)
            session.start(environment=environment)
            session.wait_for_paint()
            yield session
        except BaseException as error:
            failure = error
            raise
        finally:
            try:
                session.save_log(undeclared_outputs_dir() / "session.shell.log")
            except Exception as log_error:
                if failure is None:
                    raise
                failure.add_note(f"GNOME session log capture failed: {log_error!r}")


def string_reply(reply: bytes) -> str:
    output = reply.decode().strip()
    parsed = ast.literal_eval(output)
    if not isinstance(parsed, tuple) or len(parsed) != 1 or not isinstance(parsed[0], str):
        raise RuntimeError(f"Unexpected D-Bus string reply: {output!r}")
    return parsed[0]


def bool_reply(reply: bytes) -> bool:
    # gdbus prints a boolean reply as `(true,)`, which is not a Python literal.
    match = re.fullmatch(r"\((true|false),\)", reply.decode().strip())
    if match is None:
        raise RuntimeError(f"Unexpected D-Bus boolean reply: {reply!r}")
    return match[1] == "true"


def crop_panel_menu(full: Image.Image, geometry: tuple[int, int, int, int], *, left_padding: int = 0) -> Image.Image:
    x, y, width, height = geometry
    left, bottom = max(0, x - left_padding), min(full.height, y + height)
    if width <= 0 or height <= 0 or left >= full.width or bottom <= 0:
        raise AssertionError(f"menu lies outside the screenshot: {geometry}, screen={full.size}")
    return full.crop((left, 0, full.width, bottom))


@dataclass(frozen=True)
class GnomeMenuCapture:
    """Publish crops from a shared GNOME session under one test's output identity.

    With `layout_debug`, each capture also publishes the shell's actor tree as JSON and the
    screenshot with every actor outlined. The session's extension must export `GetActorTree`.
    """

    session: GnomeSession
    outputs: BoundTestOutputs
    title: str
    layout_debug: bool = False

    def capture(
        self, geometry: tuple[int, int, int, int], *, label: str, checkpoint: str | None = None, left_padding: int = 0
    ) -> Path:
        tree = self.session.actor_tree() if self.layout_debug else None
        with Image.open(BytesIO(self.session.screenshot())) as full:
            if tree is not None:
                self._publish_layout(
                    tree, full, geometry, label=label, checkpoint=checkpoint, left_padding=left_padding
                )
            cropped = crop_panel_menu(full, geometry, left_padding=left_padding)
            png = BytesIO()
            cropped.save(png, format="PNG")
        return self.outputs.publish(
            checkpoint=checkpoint, role="screenshot", data=png.getvalue(), suffix="png", label=label, title=self.title
        )

    def _publish_layout(
        self,
        tree: ActorNode,
        full: Image.Image,
        geometry: tuple[int, int, int, int],
        *,
        label: str,
        checkpoint: str | None,
        left_padding: int,
    ) -> None:
        self.outputs.publish(
            checkpoint=checkpoint,
            role="layout-tree",
            data=tree.model_dump_json(by_alias=True, indent=2),
            suffix="json",
            label=f"{label} actor tree",
            title=self.title,
        )
        png = BytesIO()
        crop_panel_menu(draw_layout_overlay(full, tree), geometry, left_padding=left_padding).save(png, format="PNG")
        self.outputs.publish(
            checkpoint=checkpoint,
            role="layout-overlay",
            data=png.getvalue(),
            suffix="png",
            label=f"{label} layout overlay",
            title=self.title,
        )
