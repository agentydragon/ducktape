# Test the Rugged llama.cpp router and its model presets.
#
# Run: nix eval --impure --file nix/nixos/tests/rugged-llama-router.nix \
#   --apply 'tests: builtins.all (t: t.expr == t.expected) (builtins.attrValues tests)'

let
  flake = builtins.getFlake "path:${toString ../../..}";
  ruggedSystem = flake.nixosConfigurations.rugged;
  nixosLib = ruggedSystem.pkgs.lib;
  rugged = ruggedSystem.config;
  routerPreset = builtins.readFile rugged.environment.etc."llama-router/models.ini".source;
  pinnedManifest = builtins.fromJSON (builtins.readFile ../hosts/rugged/llama_router_artifacts.json);
  routerPresetLines = nixosLib.splitString "\n" routerPreset;
  findLineIndex =
    predicate: lines:
    let
      search =
        index: remaining:
        if remaining == [ ] then
          null
        else if predicate (builtins.head remaining) then
          index
        else
          search (index + 1) (builtins.tail remaining);
    in
    search 0 lines;
  isPresetSectionHeader =
    line:
    builtins.stringLength line >= 2
    && builtins.substring 0 1 line == "["
    && builtins.substring (builtins.stringLength line - 1) 1 line == "]";
  sectionLines =
    section:
    let
      start = findLineIndex (line: line == "[${section}]") routerPresetLines;
      takeUntilHeader =
        remaining:
        if remaining == [ ] || isPresetSectionHeader (builtins.head remaining) then
          [ ]
        else
          [ (builtins.head remaining) ] ++ takeUntilHeader (builtins.tail remaining);
    in
    if start == null then [ ] else takeUntilHeader (nixosLib.drop (start + 1) routerPresetLines);
  hasRouterPresetLineIn = section: line: builtins.elem line (sectionLines section);
  gemmaLongModelSha =
    pinnedManifest.artifacts.${pinnedManifest.profiles.rugged-gemma4-e2b-it-qat-long-128k-b128.model_artifact}.sha256;
  qwenLongModelSha =
    pinnedManifest.artifacts.${(builtins.getAttr "rugged-qwen35-0.8b-256k" pinnedManifest.profiles).model_artifact}.sha256;
  picker = import ../../home/hosts/rugged-opencode-models.nix { lib = nixosLib; };
  providers = rugged.home-manager.users.agentydragon.ducktape.opencode.providers;
  routerService = rugged.systemd.services.llama-cpp;
  migration = rugged.systemd.services.rugged-llama-stage;
  provisionService = rugged.systemd.services.rugged-llama-model-provision;
in
{
  test_router_is_the_only_local_inference_service = {
    expr = {
      router_enabled = rugged.ducktape.localLlm.llamaRouter.enable;
      ollama_disabled =
        !rugged.services.ollama.enable && !(rugged.systemd.services ? ollama-model-prefetch);
      router_service_installed = builtins.elem "multi-user.target" routerService.wantedBy;
      router_requires_cached_model_mount =
        routerService.unitConfig.RequiresMountsFor == "/var/lib/rugged-llm/models";
      router_is_independent_of_provisioner =
        !(builtins.elem "rugged-llama-model-provision.service" routerService.requires)
        && !(builtins.elem "rugged-llama-model-provision.service" routerService.after);
      router_reuses_the_persistent_cache_owner =
        routerService.serviceConfig.User == "ollama"
        && routerService.serviceConfig.Group == "ollama"
        && routerService.serviceConfig.DynamicUser == false
        && routerService.serviceConfig.PrivateUsers == false
        && routerService.serviceConfig.MemoryDenyWriteExecute == false
        && routerService.serviceConfig.UMask == "0077"
        && rugged.users.users.ollama.isSystemUser
        && rugged.users.users.ollama.group == "ollama"
        && rugged.users.users.ollama.home == "/var/lib/rugged-llm"
        && builtins.elem "render" rugged.users.users.ollama.extraGroups;
      router_preserves_state_and_cache_paths =
        nixosLib.hasInfix "rugged-llm/models" routerService.serviceConfig.StateDirectory
        && nixosLib.hasInfix "llama-cpp" routerService.serviceConfig.StateDirectory
        && routerService.serviceConfig.WorkingDirectory == "/var/lib/llama-cpp"
        && routerService.serviceConfig.CacheDirectory == "llama-cpp"
        && builtins.elem "LLAMA_CACHE=/var/cache/llama-cpp" routerService.serviceConfig.Environment;
      router_keeps_model_cache_read_only = builtins.elem "/var/lib/rugged-llm/models" routerService.serviceConfig.ReadOnlyPaths;
      router_uses_versioned_preset_and_limits_residency =
        nixosLib.hasInfix "version = 1\n\n[*]" routerPreset
        && nixosLib.hasPrefix "${rugged.services.llama-cpp.package}/bin/llama-server " routerService.serviceConfig.ExecStart
        && builtins.all (arg: nixosLib.hasInfix " ${arg} " " ${routerService.serviceConfig.ExecStart} ") [
          "--host 127.0.0.1"
          "--port 11436"
          "--models-preset /etc/llama-router/models.ini"
          "--models-max 1"
          "--offline"
        ];
    };
    expected = {
      router_enabled = true;
      ollama_disabled = true;
      router_service_installed = true;
      router_requires_cached_model_mount = true;
      router_is_independent_of_provisioner = true;
      router_reuses_the_persistent_cache_owner = true;
      router_preserves_state_and_cache_paths = true;
      router_keeps_model_cache_read_only = true;
      router_uses_versioned_preset_and_limits_residency = true;
    };
  };

  test_router_provisioner_is_cache_first_and_independent_of_ollama = {
    expr = {
      type = provisionService.serviceConfig.Type;
      remain_after_exit = provisionService.serviceConfig.RemainAfterExit;
      user = provisionService.serviceConfig.User;
      group = provisionService.serviceConfig.Group;
      state_directory = provisionService.serviceConfig.StateDirectory;
      timeout = provisionService.serviceConfig.RuntimeMaxSec;
      restart = provisionService.serviceConfig.Restart;
      restart_sec = provisionService.serviceConfig.RestartSec;
      starts_independently = builtins.elem "multi-user.target" provisionService.wantedBy;
      umask = provisionService.serviceConfig.UMask;
      explicit_tls_ca_bundle = nixosLib.hasInfix "/etc/ssl/certs/ca-bundle.crt" provisionService.environment.SSL_CERT_FILE;
      single_store =
        provisionService.unitConfig.RequiresMountsFor == "/var/lib/rugged-llm/models"
        && provisionService.serviceConfig.ProtectHome
        && (provisionService.serviceConfig.BindReadOnlyPaths or [ ]) == [ ]
        && nixosLib.hasSuffix " /etc/llama-router/artifacts.json /var/lib/rugged-llm/models" provisionService.serviceConfig.ExecStart;
      one_time_migration =
        builtins.elem "rugged-llama-model-provision.service" migration.before
        && builtins.elem "rugged-llama-model-provision.service" migration.wantedBy
        && migration.serviceConfig.User == "ollama"
        && migration.serviceConfig.PrivateNetwork
        &&
          migration.serviceConfig.BindReadOnlyPaths
          == [ "/home/agentydragon/.local/share/rugged-llm:/run/rugged-llm-import" ]
        && migration.unitConfig.ConditionPathIsDirectory == "/home/agentydragon/.local/share/rugged-llm"
        &&
          migration.unitConfig.ConditionPathExists
          == nixosLib.mapAttrsToList (_: a: "|!/var/lib/rugged-llm/models/blobs/sha256-${a.sha256}") (
            nixosLib.filterAttrs (_: a: a ? local_file) pinnedManifest.artifacts
          )
        && nixosLib.hasSuffix " /var/lib/rugged-llm/models --stage-from /run/rugged-llm-import" migration.serviceConfig.ExecStart;
      has_no_network_online_dependency =
        !(builtins.elem "network-online.target" (provisionService.wants or [ ]))
        && !(builtins.elem "network-online.target" (provisionService.after or [ ]));
      router_restarts_when_manifest_or_preset_changes =
        builtins.length provisionService.restartTriggers == 2
        && builtins.length routerService.restartTriggers == 2
        && nixosLib.hasInfix "rugged-llama-router-artifacts.json" (
          toString (builtins.elemAt provisionService.restartTriggers 0)
        )
        && builtins.elem (builtins.elemAt provisionService.restartTriggers 0) routerService.restartTriggers
        && nixosLib.hasInfix "rugged-llama-router-models.ini" (
          toString (builtins.elemAt routerService.restartTriggers 1)
        );
      helper_change_restarts_provisioner = nixosLib.hasInfix "provision-rugged-llama-router-models" (
        toString (builtins.elemAt provisionService.restartTriggers 1)
      );
    };
    expected = {
      type = "exec";
      remain_after_exit = true;
      user = "ollama";
      group = "ollama";
      state_directory = "rugged-llm";
      timeout = "8h";
      restart = "on-failure";
      restart_sec = "5min";
      starts_independently = true;
      umask = "0077";
      explicit_tls_ca_bundle = true;
      single_store = true;
      one_time_migration = true;
      has_no_network_online_dependency = true;
      router_restarts_when_manifest_or_preset_changes = true;
      helper_change_restarts_provisioner = true;
    };
  };

  test_router_artifact_manifest_is_fully_pinned = {
    expr = {
      artifact_count = builtins.length (builtins.attrNames pinnedManifest.artifacts);
      profile_count = builtins.length (builtins.attrNames pinnedManifest.profiles);
      digests_are_sha256 = builtins.all (
        artifact: builtins.match "[0-9a-f]{64}" artifact.sha256 != null
      ) (builtins.attrValues pinnedManifest.artifacts);
      sources_are_pinned = builtins.all (
        artifact:
        if artifact ? local_file then
          !(artifact ? url) && builtins.match "[a-z0-9.-]+[.]gguf" artifact.local_file != null
        else
          nixosLib.hasSuffix ("/blobs/sha256:" + artifact.sha256) artifact.url
          ||
            builtins.match "https://huggingface[.]co/[^/]+/[^/]+/resolve/[0-9a-f]{40}/.+[.]gguf" artifact.url
            != null
      ) (builtins.attrValues pinnedManifest.artifacts);
      sizes_are_positive = builtins.all (artifact: artifact.size_bytes > 0) (
        builtins.attrValues pinnedManifest.artifacts
      );
      every_model_preset_points_at_a_pinned_blob = builtins.all (
        profile:
        if profile ? second_shard then
          builtins.any (line: nixosLib.hasSuffix "-rugged-qwen4-shards/model-00001-of-00002.gguf" line) (
            sectionLines "rugged-qwen4-35b-128k"
          )
          && pinnedManifest.artifacts.${profile.second_shard}.local_file == "q4-00002-of-00002.gguf"
        else
          nixosLib.hasInfix "model = /var/lib/rugged-llm/models/blobs/sha256-${pinnedManifest.artifacts.${profile.model_artifact}.sha256}" routerPreset
      ) (builtins.attrValues pinnedManifest.profiles);
      every_projector_preset_points_at_a_pinned_blob = builtins.all (
        profile:
        !(profile ? projector_artifact)
        || nixosLib.hasInfix "mmproj = /var/lib/rugged-llm/models/blobs/sha256-${pinnedManifest.artifacts.${profile.projector_artifact}.sha256}" routerPreset
      ) (builtins.attrValues pinnedManifest.profiles);
      long_gemma_shares_base_artifact =
        pinnedManifest.profiles.rugged-gemma4-e2b-it-qat-long-128k-b128.model_artifact
        == pinnedManifest.profiles.rugged-gemma4-e2b-it-qat.model_artifact;
    };
    expected = {
      artifact_count = 16;
      profile_count = 13;
      digests_are_sha256 = true;
      sources_are_pinned = true;
      sizes_are_positive = true;
      every_model_preset_points_at_a_pinned_blob = true;
      every_projector_preset_points_at_a_pinned_blob = true;
      long_gemma_shares_base_artifact = true;
    };
  };

  test_router_preserves_the_qualified_gemma_profile = {
    expr =
      builtins.all (hasRouterPresetLineIn "*") [
        "cache-type-k = f16"
        "cache-type-v = f16"
        "flash-attn = off"
        "reasoning = off"
      ]
      && builtins.all (hasRouterPresetLineIn "rugged-gemma4-e2b-it-qat-long-128k-b128") [
        "alias = gemma4:e2b-it-qat-long-128k-b128"
        "model = /var/lib/rugged-llm/models/blobs/sha256-${gemmaLongModelSha}"
        "ctx-size = 131072"
        "batch-size = 128"
        "ubatch-size = 128"
      ];
    expected = true;
  };

  test_router_qwen35_long_profile_sets_its_own_memory_flags = {
    expr = builtins.all (hasRouterPresetLineIn "rugged-qwen35-0.8b-256k") [
      "alias = qwen3.5:0.8b-long-256k-b256"
      "model = /var/lib/rugged-llm/models/blobs/sha256-${qwenLongModelSha}"
      "ctx-size = 262144"
      "batch-size = 256"
      "ubatch-size = 256"
      "cache-type-k = q4_0"
      "cache-type-v = q4_0"
      "flash-attn = on"
    ];
    expected = true;
  };

  test_router_qwen35_9b_coding_profile = {
    expr =
      let
        section = "rugged-qwen35-9b-128k";
        model = pinnedManifest.artifacts.${pinnedManifest.profiles.${section}.model_artifact};
      in
      builtins.all (hasRouterPresetLineIn section) [
        "alias = qwen3.5:9b-q4_K_M-128k"
        "model = /var/lib/rugged-llm/models/blobs/sha256-${model.sha256}"
        "ctx-size = 139264"
        "reasoning = on"
        "load-mode = dio"
        "batch-size = 256"
        "ubatch-size = 256"
        "cache-type-k = q4_0"
        "cache-type-v = q4_0"
        "flash-attn = on"
        "fit = off"
      ]
      && builtins.any (
        line:
        nixosLib.hasPrefix "chat-template-file = " line && nixosLib.hasSuffix "-rugged-qwen35-9b.jinja" line
      ) (sectionLines section);
    expected = true;
  };

  test_opencode_picker_matches_router = {
    expr = {
      selectors = builtins.attrNames picker.models;
      default_is_minicpm = nixosLib.hasInfix "RUGGED_OPENCODE_MODEL:-minicpm5-15b-160k" (
        picker.selectModel (_: "")
      );
      local_models = builtins.attrNames providers.rugged.models;
      has_litert = providers ? rugged-litert;
      routed = builtins.all (
        entry:
        let
          model = providers.rugged.models.${entry.id};
          has = hasRouterPresetLineIn entry.profile;
        in
        has "alias = ${entry.id}"
        && has "ctx-size = ${toString model.limit.context}"
        && model.capabilities.tools
        && model.limit.output < model.limit.context
        && (
          if entry.profile == "rugged-minicpm5-15b-160k" then
            !model.capabilities.reasoning.supported
          else
            model.capabilities.reasoning.supported && model.compatibility.reasoningField == "reasoning_content"
        )
      ) (builtins.attrValues picker.models);
    };
    expected = {
      selectors = [
        "flint11-40b-160k"
        "minicpm5-15b-160k"
        "muse-glimmer-30b-32k"
        "neutrino2-64k"
        "qwen3.5-9b-128k"
        "qwen4-35b-128k"
      ];
      default_is_minicpm = true;
      local_models = [
        "flint:1.1-40b-a2.5b-ud-iq3_xxs-160k"
        "minicpm5:15b-a2.5b-q4_K_M-160k"
        "muse-glimmer:1.5-30b-int4-32k"
        "neutrino:2-packed-64k"
        "qwen3.5:9b-q4_K_M-128k"
        "qwen4:35b-a3b-ud-iq3_xxs-128k"
      ];
      has_litert = false;
      routed = true;
    };
  };

  test_router_new_presets = {
    expr =
      builtins.all (hasRouterPresetLineIn "rugged-qwen4-35b-128k") [
        "lazy-mode = on"
        "override-tensor = per_layer_token_embd=CPU"
      ]
      && hasRouterPresetLineIn "rugged-muse-glimmer-30b-32k" "cache-type-v = q4_0"
      && builtins.all (hasRouterPresetLineIn "rugged-neutrino2-64k") [
        "cache-type-k = f16"
        "cache-type-v = f16"
        "reasoning-budget = 4096"
      ];
    expected = true;
  };

  test_router_minicpm5_15b_coding_profile = {
    expr =
      let
        section = "rugged-minicpm5-15b-160k";
        model = pinnedManifest.artifacts.${pinnedManifest.profiles.${section}.model_artifact};
      in
      builtins.all (hasRouterPresetLineIn section) [
        "alias = minicpm5:15b-a2.5b-q4_K_M-160k"
        "model = /var/lib/rugged-llm/models/blobs/sha256-${model.sha256}"
        "ctx-size = 163840"
        "load-mode = dio"
        "batch-size = 512"
        "ubatch-size = 512"
        "cache-type-k = q4_0"
        "cache-type-v = q4_0"
        "flash-attn = on"
        "fit = off"
      ];
    expected = true;
  };

  test_router_flint_11_coding_profile = {
    expr =
      let
        section = "rugged-flint11-40b-160k";
        model = pinnedManifest.artifacts.${pinnedManifest.profiles.${section}.model_artifact};
      in
      builtins.all (hasRouterPresetLineIn section) [
        "alias = flint:1.1-40b-a2.5b-ud-iq3_xxs-160k"
        "model = /var/lib/rugged-llm/models/blobs/sha256-${model.sha256}"
        "ctx-size = 163840"
        "load-mode = dio"
        "warmup = false"
        "cache-ram = 0"
        "ctx-checkpoints = 4"
        "cache-type-k = q4_0"
        "cache-type-v = q4_0"
        "flash-attn = on"
        "fit = off"
        "reasoning = auto"
        "temp = 1.0"
        "top-p = 0.95"
        "top-k = 20"
        "min-p = 0"
      ];
    expected = true;
  };
}
