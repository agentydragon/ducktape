# The derivations nix-attic-push builds + pushes, as two attrsets consumed by
# flake.nix as `atticPushTargets.<system>.{main,public}`. nix-fast-build
# evaluates and builds them in parallel; the driver streams successful outputs
# to Attic. Only main uses `--skip-cached`, since public must receive paths
# already available in the private main cache. See nix_attic_build_and_push.py.
#
#   main   — every target: all cache-eligible ducktape package outputs (including
#            the full shared Python lockfile closure any of them pulls in — see
#            #3298/#7078) + all remaining NixOS toplevels + home activation
#            packages + bootstrap packages + command-policy checks + the Bazel
#            contract test image.
#            Parked Haku managed-agent,
#            agent-box, and gecko NixOS systems are excluded from this CI cache.
#            Flake-specific image outputs are not part of `ducktapePkgs`, the
#            package set passed to these targets.
#            Pushed to the broadly readable `main` cache.
#   public — the bootstrap subset only, also pushed to the anonymous `public`
#            cache (a fresh Claude Code web session substitutes these before any
#            credential exists).
#
# ducktapePkgs only, never gafferPkgs: the caller passes exactly the public
# `./nix/packages` attrset, not the private `./nix/packages/gaffer.nix` one, so
# gaffer-private's own packages never enter the broadly readable `main` cache —
# same boundary the drivefs isolation below enforces for the one leak vector
# through a NixOS/home closure. See cluster/docs/nix_cache.md
# "Private-binary isolation (drivefs)".
#
# drivefs isolation: force services.google-drive off for any home-manager user
# that enables it (currently wyrm2, rugged), so the private gaffer drivefs
# closure never enters the broadly readable `main` cache. Those hosts pull
# drivefs straight from the restricted `gaffer` cache at `nixos-rebuild switch`.
# Reading the enable bool from OUTSIDE the module (via config) avoids the
# infinite recursion an in-module options-existence guard would cause.
# attrByPath returns the default when any path segment is absent — covering
# hosts/users where the option (or home-manager itself) isn't declared, where a
# direct read would throw (and tryEval would NOT catch it: it only traps
# `throw`/`assert`, not attribute-missing errors).
{
  self,
  lib,
  system,
  ducktapePkgs,
}:
let
  gdriveEnabled = cfg: lib.attrByPath [ "services" "google-drive" "enable" ] false cfg;

  forceGdriveOff = { lib, ... }: { services.google-drive.enable = lib.mkForce false; };

  nixosToplevel =
    name:
    let
      cfg = self.nixosConfigurations.${name};
      users = lib.attrByPath [ "home-manager" "users" ] { } cfg.config;
      anyGdrive = lib.any (u: gdriveEnabled users.${u}) (builtins.attrNames users);
      final =
        if anyGdrive then
          cfg.extendModules { modules = [ { home-manager.sharedModules = [ forceGdriveOff ]; } ]; }
        else
          cfg;
    in
    final.config.system.build.toplevel;

  # Force nixGL off for every home target: nixGL's `builtins.currentTime` driver
  # sniffing needs impure eval, which nix-fast-build can't do (it has no --impure
  # and pure-eval=false doesn't expose currentTime). Deterministic no-op for
  # isNixOS/headless configs (nixGL already off there); on atlas it drops the thin
  # OpenGL wrappers, which rebuild at its real `home-manager switch --impure`.
  homeActivation =
    name:
    let
      cfg = self.homeConfigurations.${name};
      final = cfg.extendModules {
        specialArgs = {
          nixGLEnabled = false;
        };
        modules = lib.optional (gdriveEnabled cfg.config) forceGdriveOff;
      };
    in
    final.activationPackage;

  # Bootstrap tool environments used by CI and agent hosts before validation works.
  bootstrap =
    lib.genAttrs [
      "bb"
      "bbr"
      "bbapi"
      "devtools"
      "precommit"
      "ansible"
      "agent-haku"
      "pr-visuals"
    ] (n: self.packages.${system}.${n})
    // {
      devShell = self.devShells.${system}.default;
    };

  # Flake-specific images require explicit inclusion below; ducktapePkgs
  # contains only the shared package set.
  atticPackages = ducktapePkgs;
  # Keep parked guest system closures out of automatic Attic builds while
  # retaining their NixOS configurations and image outputs for manual builds.
  atticNixosConfigurations = builtins.removeAttrs self.nixosConfigurations [
    "haku-managed-agent"
    "agent-box"
    "gecko"
  ];

  prefix = p: lib.mapAttrs' (n: v: lib.nameValuePair "${p}-${n}" v);
in
{
  main =
    prefix "pkg" atticPackages
    // prefix "nixos" (lib.genAttrs (builtins.attrNames atticNixosConfigurations) nixosToplevel)
    // prefix "home" (lib.genAttrs (builtins.attrNames self.homeConfigurations) homeActivation)
    // prefix "bootstrap" bootstrap
    // {
      # Cache the final tarball too: caching the NixOS toplevel alone still
      # leaves each contract run repackaging and compressing the same image.
      image-bazel-test-docker = self.packages.${system}.bazel-test-docker;
      # Cache successful check markers so CI can substitute them without
      # downloading their build dependencies (including the Codex binary).
      check-claude-code-permissions = self.checks.${system}.claude-code-permissions;
      check-codex-execpolicy-evaluation = self.checks.${system}.codex-execpolicy-evaluation;
      check-gemini-cli-integration = self.checks.${system}.gemini-cli-integration;
    };

  public = prefix "bootstrap" bootstrap;
}
