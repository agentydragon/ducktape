# Run from an evaluation checkout with nix run /path/to/ducktape#rugged-opencode-eval.
{ pkgs, pkgsUnstable }:
let
  inherit (import ../../home/hosts/rugged-opencode-models.nix { inherit (pkgs) lib; })
    localOnly
    provider
    ;
  offlineProvider = "rugged-offline";
  permission = effect: action: {
    inherit action effect;
    resource = "*";
  };
  offlineConfig = pkgs.writeText "rugged-opencode-eval.json" (
    builtins.toJSON (
      localOnly offlineProvider
      // {
        "$schema" = "https://opencode.ai/config.json";
        default_agent = "local-build";
        experimental.subagent_depth = 0;
        update = "disable";
        agents.local-build = {
          steps = 20;
          permissions = [
            (permission "deny" "*")
          ]
          ++ map (permission "allow") [
            "read"
            "edit"
            "shell"
            "glob"
            "grep"
            "list"
          ];
        };
        providers.${offlineProvider} = provider // {
          settings = provider.settings // {
            baseURL = "http://127.0.0.1:{env:RUGGED_OPENCODE_BACKEND_PORT}/v1";
          };
          body = {
            temperature = 0.2;
            top_p = 0.95;
          };
        };
      }
    )
  );
in
pkgs.writeShellApplication {
  name = "rugged-opencode-eval";
  runtimeInputs = [
    pkgs.bubblewrap
    pkgs.git
  ];
  text = ''
    if [[ -z "''${PWD:-}" ]]; then
      echo "run this from the project directory you want OpenCode to edit" >&2
      exit 2
    fi
    workspace="$(pwd -P)"
    backend_port="''${RUGGED_OPENCODE_BACKEND_PORT:-11436}"

    if [[ ! "$backend_port" =~ ^[0-9]+$ ]] || (( backend_port < 1 || backend_port > 65535 )); then
      echo "invalid RUGGED_OPENCODE_BACKEND_PORT: $backend_port" >&2
      exit 2
    fi

    git_dir="$(git -C "$workspace" rev-parse --absolute-git-dir 2>/dev/null || true)"
    git_common_dir="$(git -C "$workspace" rev-parse --path-format=absolute --git-common-dir 2>/dev/null || true)"
    if [[ -n "$git_dir" && ( "$workspace/" == "$git_dir/"* || "$workspace/" == "$git_common_dir/"* ) ]]; then
      echo "run this from a working directory outside Git metadata" >&2
      exit 2
    fi

    # Cover the original .git directory or worktree pointer after making the checkout writable.
    bwrap_args=(
      ${pkgs.bubblewrap}/bin/bwrap
      --ro-bind / /
      --dev /dev
      --proc /proc
      --tmpfs /home
      --tmpfs /root
      --tmpfs /tmp
      --dir "$workspace"
      --bind "$workspace" "$workspace"
      --ro-bind-try "$workspace/.git" "$workspace/.git"
      --dir /tmp/offline-home
      --dir /tmp/offline-home/.config/opencode
      --ro-bind ${offlineConfig} /tmp/offline-home/.config/opencode/opencode.json
      --dir /tmp/offline-home/.cache
      --dir /tmp/offline-home/.local
      --dir /tmp/offline-home/.local/share
      --dir /tmp/offline-home/.local/state
    )
    if [[ -n "$git_dir" && -n "$git_common_dir" ]]; then
      bwrap_args+=(
        --dir /tmp/offline-git
        --dir /tmp/offline-git/worktree
        --dir /tmp/offline-git/common
        --ro-bind "$git_dir" /tmp/offline-git/worktree
        --ro-bind "$git_common_dir" /tmp/offline-git/common
      )
    fi
    bwrap_args+=(
      --clearenv
      --setenv PATH "$PATH"
      --setenv HOME /tmp/offline-home
      --setenv XDG_CONFIG_HOME /tmp/offline-home/.config
      --setenv XDG_CACHE_HOME /tmp/offline-home/.cache
      --setenv XDG_DATA_HOME /tmp/offline-home/.local/share
      --setenv XDG_STATE_HOME /tmp/offline-home/.local/state
      --setenv TMPDIR /tmp
      --setenv LANG "''${LANG:-C.UTF-8}"
      --setenv TERM "''${TERM:-xterm-256color}"
      --setenv GIT_OPTIONAL_LOCKS 0
      --setenv RUGGED_OPENCODE_BACKEND_PORT "$backend_port"
    )
    if [[ -n "$git_dir" && -n "$git_common_dir" ]]; then
      bwrap_args+=(
        --setenv GIT_DIR /tmp/offline-git/worktree
        --setenv GIT_COMMON_DIR /tmp/offline-git/common
        --setenv GIT_WORK_TREE "$workspace"
      )
    fi
    bwrap_args+=(
      --chdir "$workspace"
      --
      ${pkgsUnstable.opencode}/bin/opencode --standalone
      "$@"
    )
    # TODO: Consider optional network isolation that still permits the selected local backend.
    echo "Local OpenCode: using host loopback llama.cpp router port $backend_port; network access is not isolated." >&2
    exec "''${bwrap_args[@]}"
  '';
}
