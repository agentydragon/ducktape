# Run from an evaluation checkout with nix run /path/to/ducktape#rugged-opencode-eval.
{ pkgs, pkgsUnstable }:
let
  inherit (import ../../home/hosts/rugged-opencode-models.nix { inherit (pkgs) lib; })
    models
    selectModel
    provider
    ;
  offlineProvider = "rugged-offline";
  offlineConfigFor =
    key: model:
    builtins.toFile "rugged-opencode-offline-${key}.json" (
      builtins.toJSON {
        "$schema" = "https://opencode.ai/config.json";
        model = "${offlineProvider}/${model.id}";
        default_agent = "local-build";
        experimental.subagent_depth = 0;
        update = "disable";
        agents.local-build = {
          steps = 20;
          permissions = [
            {
              action = "*";
              resource = "*";
              effect = "deny";
            }
            {
              action = "read";
              resource = "*";
              effect = "allow";
            }
            {
              action = "edit";
              resource = "*";
              effect = "allow";
            }
            {
              action = "shell";
              resource = "*";
              effect = "allow";
            }
            {
              action = "glob";
              resource = "*";
              effect = "allow";
            }
            {
              action = "grep";
              resource = "*";
              effect = "allow";
            }
            {
              action = "list";
              resource = "*";
              effect = "allow";
            }
          ];
        };
        providers.${offlineProvider} = provider // {
          body = {
            temperature = 0.2;
            top_p = 0.95;
          };
        };
      }
    );
  offlineConfigs = builtins.mapAttrs offlineConfigFor models;
  offlineCommand = pkgs.writeShellApplication {
    name = "rugged-opencode-eval-inner";
    runtimeInputs = [
      pkgs.coreutils
      pkgs.gnused
      pkgsUnstable.opencode
    ];
    text = ''
      ${selectModel (selector: ''selected_config="${offlineConfigs.${selector}}"'')}
      selected_route="${offlineProvider}/$selected_model"
      backend_port="''${RUGGED_OPENCODE_BACKEND_PORT:-11436}"
      if [[ ! "$backend_port" =~ ^[0-9]+$ ]] || (( backend_port < 1 || backend_port > 65535 )); then
        echo "invalid RUGGED_OPENCODE_BACKEND_PORT: $backend_port" >&2
        exit 2
      fi

      config_path="$XDG_CONFIG_HOME/opencode/opencode.json"
      mkdir -p "$(dirname "$config_path")"
      cp "$selected_config" "$config_path"
      ${pkgs.gnused}/bin/sed -i \
        "s|http://127.0.0.1:11436/v1|http://127.0.0.1:$backend_port/v1|g" \
        "$config_path"

      set +e
      case "''${1:-}" in
        run|mini)
          command="$1"
          shift
          ${pkgsUnstable.opencode}/bin/opencode --standalone "$command" --model "$selected_route" --agent local-build "$@"
          ;;
        ""|-*)
          ${pkgsUnstable.opencode}/bin/opencode --standalone mini --model "$selected_route" --agent local-build "$@"
          ;;
        *)
          ${pkgsUnstable.opencode}/bin/opencode --standalone "$@"
          ;;
      esac
      result=$?
      set -e
      exit "$result"
    '';
  };

  offlineLauncher = pkgs.writeShellApplication {
    name = "rugged-opencode-eval";
    runtimeInputs = [
      pkgs.bubblewrap
      pkgs.coreutils
      pkgs.git
    ];
    text = ''
      if [[ -z "''${PWD:-}" ]]; then
        echo "run this from the project directory you want OpenCode to edit" >&2
        exit 2
      fi
      workspace="$(pwd -P)"
      backend_port="''${RUGGED_OPENCODE_BACKEND_PORT:-11436}"

      git_dir="$(git -C "$workspace" rev-parse --absolute-git-dir 2>/dev/null || true)"
      git_common_dir="$(git -C "$workspace" rev-parse --path-format=absolute --git-common-dir 2>/dev/null || true)"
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
        --dir /tmp/offline-home
        --dir /tmp/offline-home/.config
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
        --setenv RUGGED_OPENCODE_MODEL "''${RUGGED_OPENCODE_MODEL:-qwen3-4b}"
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
        ${offlineCommand}/bin/rugged-opencode-eval-inner
        "$@"
      )
      # TODO: Consider optional network isolation that still permits the selected local backend.
      echo "Local OpenCode: using host loopback llama.cpp router port $backend_port; network access is not isolated." >&2
      if "''${bwrap_args[@]}"; then
        exit 0
      else
        exit "$?"
      fi
    '';
  };
in
offlineLauncher
