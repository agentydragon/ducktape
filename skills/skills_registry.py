"""Schema of `skills_registry.json`: the skills CI releases and Nix deploys.

Stdlib only: `ci.yml` runs `release_assets.py` with the runner's bare `python3`.
"""

import dataclasses
import json

_FIELDS = {"name", "target", "nix"}


@dataclasses.dataclass(frozen=True)
class Skill:
    name: str  # skill_package name; the archive holds `<name>/SKILL.md`
    target: str  # the skill_package's `<name>_skill` pkg_zip label
    nix: bool = True  # false: released, but not pinned or deployed by Nix

    @property
    def pkg(self) -> str:
        """Release group (`release/skill-<name>/…`) and artifact-pins.json key; Nix derives it too."""
        return f"skill-{self.name}"

    @property
    def filename(self) -> str:
        """Released asset name; skill_package writes `<name>.skill`."""
        return f"{self.name}.skill"


def parse_skills(registry_json: str) -> list[Skill]:
    doc = json.loads(registry_json)
    if unknown := set(doc) - {"skills"}:
        raise ValueError(f"skills registry: unknown top-level keys {sorted(unknown)}")
    skills = []
    for entry in doc["skills"]:
        if unknown := set(entry) - _FIELDS:
            raise ValueError(f"skills registry entry {entry.get('name')!r}: unknown keys {sorted(unknown)}")
        skill = Skill(**entry)
        if not isinstance(skill.name, str) or not isinstance(skill.target, str) or not isinstance(skill.nix, bool):
            raise ValueError(f"skills registry entry {entry!r}: wrong field types")
        skills.append(skill)
    return skills
