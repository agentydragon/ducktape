# Shared skill deployment for AI agents (Claude Code, Codex, Gemini CLI, OpenCode, etc.)
#
# Returns a function: { agent, prefix, mode ? "recursive" } -> home.file entries that deploy
# skills to ~/{prefix}/skills/. `agent` selects which agent-scoped skills (agentScopes) apply.
# skills-tar is the directory assembled from pinned per-skill release archives.
# Skill contents are controlled by skill_package(srcs=...) in each skill's BUILD.bazel.
#
# Usage:
#   let mkSkills = import ./skills.nix { inherit lib pkgs siderolabs-docs skills-tar; };
#   in mkSkills { agent = "claude"; prefix = ".claude"; }
{
  lib,
  pkgs,
  siderolabs-docs,
  skills-tar,
}:
let
  # The CI-built skills archive, already unpacked into the Nix store (once, shared across prefixes).
  skillsSrc = skills-tar;
  mkSiderolabsDir = pkgs.runCommand "siderolabs-skill" { } ''
    mkdir -p "$out"
    cp ${siderolabs-docs}/public/skill.md "$out/SKILL.md"
  '';

  # Auto-discover skill directories from the unpacked archive.
  skillDirs = lib.filterAttrs (_: type: type == "directory") (builtins.readDir skillsSrc);

  agents = [
    "claude"
    "codex"
    "gemini"
    "opencode"
  ];
  # Skills installed only for the listed agents; every other skill goes to all agents.
  # Names may precede the skill's first pinned release; an absent skill is simply not deployed.
  agentScopes = {
    # Instructions for a Claude Code orchestrator driving Codex workers.
    claude_codex_workers = [ "claude" ];
  };
in
# Return a function that generates home.file entries for a given prefix.
{
  agent,
  prefix,
  mode ? "recursive",
}:
assert lib.assertOneOf "agent" agent agents;
let
  linkDir = mode == "directory-symlink";
  forAgent = lib.filterAttrs (
    skillName: _: lib.elem agent (agentScopes.${skillName} or agents)
  ) skillDirs;
  repoSkills = lib.mapAttrs' (
    skillName: _:
    lib.nameValuePair "${prefix}/skills/${skillName}" {
      source = "${skillsSrc}/${skillName}";
    }
    // lib.optionalAttrs (!linkDir) { recursive = true; }
  ) forAgent;

  externalSkills =
    if linkDir then
      {
        "${prefix}/skills/siderolabs".source = mkSiderolabsDir;
      }
    else
      {
        "${prefix}/skills/siderolabs/SKILL.md".source = "${siderolabs-docs}/public/skill.md";
      };
in
repoSkills // externalSkills
