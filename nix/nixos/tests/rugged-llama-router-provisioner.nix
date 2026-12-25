# Build and run the router artifact provisioner against a localhost fixture
# using the real pinned llama.cpp downloader, without external network access.
#
# Run: nix build --file nix/nixos/tests/rugged-llama-router-provisioner.nix --no-link --print-out-paths

let
  flake = builtins.getFlake "path:${toString ../../..}";
  inherit (flake.nixosConfigurations.rugged) config pkgs;
  inherit (config.systemd.services.rugged-llama-model-provision.serviceConfig) ExecStart;
  manifest = config.environment.etc."llama-router/artifacts.json".source;
  provisioner = builtins.head (pkgs.lib.splitString " " ExecStart);
in
pkgs.runCommand "rugged-llama-router-provisioner-test" { } ''
  ${pkgs.python3}/bin/python3 ${./test_rugged_llama_router_provisioner.py} ${provisioner} ${manifest}
  touch "$out"
''
