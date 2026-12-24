# OpenCode local-LLM provider wiring for rugged's on-device inference.
{
  lib,
  pkgs,
  pkgsUnstable,
  osConfig ? null,
  ...
}:
let
  offlineProvider = "rugged-offline";
  routerEnabled =
    if osConfig == null then false else osConfig.ducktape.localLlm.llamaRouter.enable or false;
  backendLabel = if routerEnabled then "llama.cpp router" else "Ollama";
  offlineModels = {
    qwen3_4b = {
      id = "qwen3:4b-instruct-2507-q4_K_M";
      name = "Qwen3 4B | 32k | tools OK";
      context = 32768;
      output = 4096;
      toolCall = true;
    };
    gemma4_e2b = {
      id = "gemma4:e2b-it-qat";
      name = "Gemma4 E2B QAT | 32k | tools OK (Ollama)";
      context = 32768;
      output = 8192;
      toolCall = true;
    };
    gemma4_e2b_long_128k_experimental = {
      id = "gemma4:e2b-it-qat-long-128k-b128";
      name = "Gemma4 E2B QAT | 128k EXP | recall 1/3";
      context = 131072;
      output = 4096;
      toolCall = true;
    };
    qwen35_0_8b_long_256k_experimental = {
      id = "qwen3.5:0.8b-long-256k-b256";
      name = "Qwen3.5 0.8B Q8 | 256k EXP | tools OK";
      context = 262144;
      output = 4096;
      toolCall = true;
    };
    qwen35_9b_128k = {
      id = "qwen3.5:9b-q4_K_M-128k";
      name = "Qwen3.5 9B Q4 | 128k | slow prefill";
      context = 139264;
      output = 4096;
      toolCall = true;
    };
    minicpm5_15b_160k = {
      id = "minicpm5:15b-a2.5b-q4_K_M-160k";
      name = "MiniCPM5 15B-A2.5B Q4 | 160k EXP";
      context = 163840;
      output = 8192;
      toolCall = true;
    };
    flint11_40b_160k = {
      id = "flint:1.1-40b-a2.5b-ud-iq3_xxs-160k";
      name = "Flint 1.1 40B-A2.5B IQ3 | 160k EXP";
      context = 163840;
      output = 32768;
      toolCall = true;
      reasoningField = "reasoning_content";
    };
    gemma4_e4b = {
      id = "gemma4:e4b";
      name = "Gemma4 E4B | 32k | tools OK";
      context = 32768;
      output = 4096;
      toolCall = true;
    };
    qwen2_5_coder_7b = {
      id = "qwen2.5-coder:7b";
      name = "Qwen2.5 Coder 7B | 32k | tools untested";
      context = 32768;
      output = 4096;
      toolCall = false;
    };
    qwen3_8b = {
      id = "qwen3:8b";
      name = "Qwen3 8B | 32k | tools untested";
      context = 32768;
      output = 4096;
      toolCall = false;
    };
  };
  modelsForPicker =
    if routerEnabled then
      offlineModels
    else
      builtins.removeAttrs offlineModels [
        "qwen35_0_8b_long_256k_experimental"
        "qwen35_9b_128k"
        "minicpm5_15b_160k"
        "flint11_40b_160k"
      ];
  providerModels = builtins.listToAttrs (
    map (model: {
      name = model.id;
      value = {
        inherit (model) name;
        capabilities = {
          reasoning.supported = model ? reasoningField;
          tools = model.toolCall;
        };
        limit = { inherit (model) context output; };
      }
      // lib.optionalAttrs (model ? reasoningField) {
        compatibility = { inherit (model) reasoningField; };
      };
    }) (builtins.attrValues modelsForPicker)
  );
  selectors = {
    qwen3-4b = "qwen3_4b";
    gemma4-e2b = "gemma4_e2b";
    gemma4-e2b-long-128k-experimental = "gemma4_e2b_long_128k_experimental";
    "qwen3.5-0.8b-long-256k-experimental" = "qwen35_0_8b_long_256k_experimental";
    "qwen3.5-9b-128k" = "qwen35_9b_128k";
    minicpm5-15b-160k = "minicpm5_15b_160k";
    flint11-40b-160k = "flint11_40b_160k";
    gemma4-e4b = "gemma4_e4b";
    "qwen2.5-coder-7b" = "qwen2_5_coder_7b";
    qwen3-8b = "qwen3_8b";
  };
  selectModel = forEvaluation: ''
    case "''${RUGGED_OPENCODE_MODEL:-qwen3-4b}" in
      ${lib.concatStringsSep "\n" (
        lib.mapAttrsToList (
          selector: key:
          if builtins.hasAttr key modelsForPicker then
            ''
                ${selector})
                  selected_model="${offlineModels.${key}.id}"
              ${lib.optionalString forEvaluation ''selected_config="${offlineConfigs.${key}}"''}
                  ;;
            ''
          else
            ''
              ${selector})
                echo "This model requires the rugged llama.cpp router" >&2
                exit 2
                ;;
            ''
        ) selectors
      )}
      *)
        echo "unsupported local model selector: $RUGGED_OPENCODE_MODEL" >&2
        exit 2
        ;;
    esac
  '';
  dailyLauncher = pkgs.writeShellApplication {
    name = "rugged-opencode-offline";
    text = ''
      ${selectModel false}
      case "''${1:-}" in
        run|mini)
          command="$1"
          shift
          exec ${pkgsUnstable.opencode}/bin/opencode "$command" --model "rugged/$selected_model" "$@"
          ;;
        ""|-*)
          exec ${pkgsUnstable.opencode}/bin/opencode mini --model "rugged/$selected_model" "$@"
          ;;
        *)
          exec ${pkgsUnstable.opencode}/bin/opencode "$@"
          ;;
      esac
    '';
  };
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
        providers.${offlineProvider} = {
          package = "aisdk:@ai-sdk/openai-compatible";
          name = if routerEnabled then "Rugged local llama.cpp router" else "Rugged local Ollama";
          settings = {
            baseURL = "http://127.0.0.1:11436/v1";
            timeout = false;
            headerTimeout = false;
            chunkTimeout = false;
          };
          body = {
            temperature = 0.2;
            top_p = 0.95;
          };
          models = providerModels;
        };
      }
    );
  offlineConfigs = builtins.mapAttrs offlineConfigFor offlineModels;
  offlineCommand = pkgs.writeShellApplication {
    name = "rugged-opencode-eval-inner";
    runtimeInputs = [
      pkgs.coreutils
      pkgs.gnused
      pkgsUnstable.opencode
    ];
    text = ''
      ${selectModel true}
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
      echo "Local OpenCode: using host loopback ${backendLabel} port $backend_port; network access is not isolated." >&2
      if "''${bwrap_args[@]}"; then
        exit 0
      else
        exit "$?"
      fi
    '';
  };
in
{
  ducktape.opencode.providers = {
    # On-device model endpoint; the router is mutually exclusive with Ollama.
    rugged = {
      package = "aisdk:@ai-sdk/openai-compatible";
      name = "Rugged local ${backendLabel}";
      settings = {
        baseURL = "http://127.0.0.1:11436/v1";
        timeout = false;
        headerTimeout = false;
        chunkTimeout = false;
      };
      models = providerModels;
    };

    # Gemma 4 on local Intel iGPU via Google LiteRT-LM. Start separately:
    #   litert-lm serve --host 127.0.0.1 --port 9379 --enable-speculative-decoding=true
    rugged-litert = {
      package = "aisdk:@ai-sdk/openai-compatible";
      name = "Rugged local LiteRT-LM";
      settings.baseURL = "http://127.0.0.1:9379/v1";
      # The current Gemma 4 E2B LiteRT artifact rewrites its magic-number target
      # to 32000 tokens, so advertise that as the usable full context here rather
      # than Ollama's larger GGUF/QAT context.
      models."gemma4-e2b-it,gpu,32000" = {
        name = "Gemma 4 E2B LiteRT-LM MTP 32k (rugged iGPU)";
        capabilities = {
          reasoning.supported = false;
          # The endpoint requires max_completion_tokens (max_tokens is ignored).
          # Three raw structured tool calls and a tool-result follow-up passed;
          # a full OpenCode agent task is still unverified, so keep calls disabled.
          tools = false;
        };
        limit = {
          context = 32000;
          output = 8192;
        };
      };
    };
  };

  home.packages = [
    dailyLauncher
    offlineLauncher
  ];
}
