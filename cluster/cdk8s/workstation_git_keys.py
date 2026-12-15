"""Per-workstation SSH public keys that the human account uses for git on Forgejo and GitLab."""

from python.runfiles import Runfiles

WORKSTATIONS = ("atlas", "iguana", "rugged", "wyrm2")


def read_public_keys() -> dict[str, str]:
    """Return each workstation's `ssh_keys/<host>-forgejo.pub` line, comment included."""
    root = Runfiles.CreateOrRaise().root()
    return {host: (root / f"ducktape/ssh_keys/{host}-forgejo.pub").read_text().strip() for host in WORKSTATIONS}
