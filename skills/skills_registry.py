"""Schema of `skills_registry.json`: the skills CI releases and Nix deploys."""

from pydantic import BaseModel, ConfigDict, Field


class Skill(BaseModel):
    model_config = ConfigDict(extra="forbid", frozen=True)

    name: str = Field(description="skill_package name; the archive holds `<name>/SKILL.md`")
    target: str = Field(description="the skill_package's `<name>_skill` pkg_zip label")
    nix: bool = Field(default=True, description="false: released, but not pinned or deployed by Nix")

    @property
    def pkg(self) -> str:
        """Release group (`release/skill-<name>/…`) and artifact-pins.json key; Nix derives it too."""
        return f"skill-{self.name}"

    @property
    def filename(self) -> str:
        """Released asset name; skill_package writes `<name>.skill`."""
        return f"{self.name}.skill"


class SkillsRegistry(BaseModel):
    model_config = ConfigDict(extra="forbid")

    skills: list[Skill]
