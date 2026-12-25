# Run: nix build --file nix/nixos/tests/rugged-llama-router.nix --no-link
let
  flake = builtins.getFlake "path:${toString ../../..}";
  inherit (flake.nixosConfigurations.rugged) config pkgs;
  inherit (pkgs) lib;
  inherit (builtins) elem;
  inherit (config.systemd) services;
  router = services.llama-cpp;
  provision = services.rugged-llama-model-provision;
  stage = services.rugged-llama-stage;
  provisionUnit = "rugged-llama-model-provision.service";
  store = "/var/lib/rugged-llm/models";
  legacy = "/home/agentydragon/.local/share/rugged-llm";
  manifest = config.environment.etc."llama-router/artifacts.json".source;
  preset = config.environment.etc."llama-router/models.ini".source;
  pins = lib.importJSON ../hosts/rugged/llama_router_artifacts.json;
  localFiles = lib.filterAttrs (_: a: a ? local_file) pins.artifacts;
  home = config.home-manager.users.agentydragon;
  inherit (home.ducktape.opencode) providers;
  overlay = builtins.fromJSON home.xdg.configFile."opencode/rugged.json".text;
  clients = pkgs.writeText "rugged-opencode-models.json" (builtins.toJSON providers.rugged.models);
in
assert config.ducktape.localLlm.llamaRouter.enable;
assert !config.services.ollama.enable && !(services ? ollama-model-prefetch);
assert config.users.users.ollama.isSystemUser;
assert config.users.users.ollama.group == "ollama";
assert config.users.users.ollama.home == "/var/lib/rugged-llm";
assert elem "render" config.users.users.ollama.extraGroups;
assert builtins.all
  (
    unit:
    elem "multi-user.target" unit.wantedBy
    && unit.unitConfig.RequiresMountsFor == store
    && unit.serviceConfig.User == "ollama"
    && unit.serviceConfig.Group == "ollama"
    && unit.serviceConfig.UMask == "0077"
    && elem manifest unit.restartTriggers
  )
  [
    router
    provision
  ];

# The offline router can start before the weights arrive.
assert !(elem provisionUnit (router.requires ++ router.after));
assert elem preset router.restartTriggers;
assert !router.serviceConfig.DynamicUser && !router.serviceConfig.PrivateUsers;
assert !router.serviceConfig.MemoryDenyWriteExecute;
assert elem store router.serviceConfig.ReadOnlyPaths;
assert lib.hasInfix "rugged-llm/models" router.serviceConfig.StateDirectory;
assert lib.hasInfix "llama-cpp" router.serviceConfig.StateDirectory;
assert router.serviceConfig.WorkingDirectory == "/var/lib/llama-cpp";
assert router.serviceConfig.CacheDirectory == "llama-cpp";
assert elem "LLAMA_CACHE=/var/cache/llama-cpp" router.serviceConfig.Environment;
assert lib.hasPrefix "${config.services.llama-cpp.package}/bin/llama-server "
  router.serviceConfig.ExecStart;
assert builtins.all (arg: lib.hasInfix " ${arg} " " ${router.serviceConfig.ExecStart} ") [
  "--host 127.0.0.1"
  "--port 11436"
  "--models-preset /etc/llama-router/models.ini"
  "--models-max 1"
  "--offline"
];

assert !(elem "network-online.target" (provision.wants ++ provision.after));
assert provision.serviceConfig.Type == "exec" && provision.serviceConfig.RemainAfterExit;
assert provision.serviceConfig.StateDirectory == "rugged-llm";
assert provision.serviceConfig.RuntimeMaxSec == "8h";
assert
  provision.serviceConfig.Restart == "on-failure" && provision.serviceConfig.RestartSec == "5min";
assert lib.hasSuffix "/etc/ssl/certs/ca-bundle.crt" provision.environment.SSL_CERT_FILE;
assert
  provision.serviceConfig.ProtectHome && (provision.serviceConfig.BindReadOnlyPaths or [ ]) == [ ];
assert lib.hasSuffix " /etc/llama-router/artifacts.json ${store}" provision.serviceConfig.ExecStart;
assert builtins.any (
  trigger: lib.hasPrefix "${trigger}/bin/" provision.serviceConfig.ExecStart
) provision.restartTriggers;

# Only the temporary staging unit can see the old inbox.
assert elem provisionUnit stage.before && elem provisionUnit stage.wantedBy;
assert stage.serviceConfig.User == "ollama" && stage.serviceConfig.PrivateNetwork;
assert stage.serviceConfig.BindReadOnlyPaths == [ "${legacy}:/run/rugged-llm-import" ];
assert stage.unitConfig.ConditionPathIsDirectory == legacy;
assert
  stage.unitConfig.ConditionPathExists
  == lib.mapAttrsToList (_: a: "|!${store}/blobs/sha256-${a.sha256}") localFiles;
assert lib.hasSuffix " ${store} --stage-from /run/rugged-llm-import" stage.serviceConfig.ExecStart;

assert !(providers ? rugged-litert);
assert overlay.model == "rugged/minicpm5:15b-a2.5b-q4_K_M-160k";
assert
  overlay.policies == [
    {
      action = "provider.use";
      resource = "*";
      effect = "deny";
    }
    {
      action = "provider.use";
      resource = "rugged";
      effect = "allow";
    }
  ];
assert builtins.any (p: (p.name or "") == "rugged-opencode") home.home.packages;
pkgs.runCommand "rugged-llama-router-test" { } ''
  ${pkgs.python3}/bin/python3 ${./test_rugged_llama_router.py} ${preset} ${manifest} ${clients}
  touch "$out"
''
