# OpenCode configuration (https://opencode.ai/docs/providers/).
#
# This module owns the shared defaults (skills, MCP servers from
# nix/home/mcp-servers.nix) plus a typed `providers` extension point.
# Host-specific local-LLM wiring belongs in that host's own config, which sets
# `ducktape.opencode.providers.<name> = { ... }` — this module never needs to
# know which host has which GPU.
{
  config,
  lib,
  sharedSkillsArgs,
  ...
}:
let
  mkSkills = import ../skills.nix sharedSkillsArgs;
  mcpServers = import ../mcp-servers.nix;
  cfg = config.ducktape.opencode;

  opencodeModelType = lib.types.submodule {
    options = {
      name = lib.mkOption {
        type = lib.types.str;
        description = "Display name shown in the OpenCode model picker.";
      };
      capabilities = lib.mkOption {
        type = lib.types.submodule {
          options = {
            tools = lib.mkOption {
              type = lib.types.bool;
              description = "Whether this model supports tool calling.";
            };
            reasoning.supported = lib.mkOption {
              type = lib.types.bool;
              description = "Whether this model exposes reasoning.";
            };
            reasoning.effort = lib.mkOption {
              type = lib.types.nullOr (lib.types.listOf lib.types.str);
              default = null;
              description = "Supported reasoning effort variants.";
            };
          };
        };
        description = "Model capabilities exposed to OpenCode.";
      };
      compatibility.reasoningField = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        description = "OpenAI-compatible response field used for reasoning replay.";
      };
      limit = lib.mkOption {
        type = lib.types.submodule {
          options = {
            context = lib.mkOption {
              type = lib.types.ints.positive;
              description = "Max context tokens OpenCode will send to this model.";
            };
            output = lib.mkOption {
              type = lib.types.ints.positive;
              description = "Max output tokens OpenCode will request from this model.";
            };
          };
        };
        description = "Context/output token limits OpenCode enforces for this model.";
      };
    };
  };

  opencodeProviderType = lib.types.submodule {
    options = {
      package = lib.mkOption {
        type = lib.types.str;
        description = "npm package implementing this provider's AI SDK adapter.";
      };
      name = lib.mkOption {
        type = lib.types.str;
        description = "Display name shown in the OpenCode provider picker.";
      };
      settings = lib.mkOption {
        type = lib.types.submodule {
          options =
            (lib.genAttrs [ "timeout" "headerTimeout" "chunkTimeout" ] (
              name:
              lib.mkOption {
                type = lib.types.nullOr (lib.types.either lib.types.bool lib.types.ints.positive);
                default = null;
                description = "Optional AI SDK ${name} in milliseconds; false disables the timeout.";
              }
            ))
            // {
              apiKey = lib.mkOption {
                type = lib.types.nullOr lib.types.str;
                default = null;
                description = "OpenCode runtime secret reference, such as a file substitution.";
              };
              baseURL = lib.mkOption {
                type = lib.types.str;
                description = "OpenAI-compatible base URL for this provider's server.";
              };
            };
        };
        description = "Provider-level options passed to the AI SDK adapter.";
      };
      models = lib.mkOption {
        type = lib.types.attrsOf opencodeModelType;
        default = { };
        description = "Models exposed under this provider, keyed by model id.";
      };
    };
  };

  # Drop attrset values assigned `null` (e.g. an unset timeout) so they
  # never render as a literal `"key": null` in opencode.json.
  stripNulls =
    value:
    if builtins.isAttrs value then
      lib.mapAttrs (_: stripNulls) (lib.filterAttrs (_: v: v != null) value)
    else if builtins.isList value then
      map stripNulls value
    else
      value;

  opencodeConfig = stripNulls {
    "$schema" = "https://opencode.ai/config.json";
    mcp.servers = lib.mapAttrs (name: server: {
      type = "remote";
      inherit (server) url;
    }) mcpServers;
    inherit (cfg) providers;
  };
in
{
  options.ducktape.opencode.providers = lib.mkOption {
    type = lib.types.attrsOf opencodeProviderType;
    default = { };
    description = ''
      OpenCode provider entries (https://opencode.ai/docs/providers/), keyed by
      provider id. Host configs contribute their own local-LLM wiring here
      instead of this module hardcoding per-host hardware.
    '';
  };

  config = {
    # Write opencode.json to ~/.config/opencode/
    xdg.configFile."opencode/opencode.json" = {
      text = builtins.toJSON opencodeConfig;
    };

    # Deploy skills to ~/.config/opencode/skills/ (shared with Claude Code, Gemini CLI)
    home.file = mkSkills {
      agent = "opencode";
      prefix = ".config/opencode";
    };
  };
}
