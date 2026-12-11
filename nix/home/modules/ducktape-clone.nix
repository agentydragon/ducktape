{
  config,
  ducktapePackages,
  lib,
  ...
}:
let
  cfg = config.ducktape.cloneConfig;
  cloneConfig = ducktapePackages.ducktape-clone-config;
in
{
  options.ducktape.cloneConfig.paths = lib.mkOption {
    type = lib.types.listOf lib.types.str;
    default = [ "${config.home.homeDirectory}/code/ducktape" ];
    description = "Ducktape clones whose Git fetch policy is applied on activation.";
  };

  config = lib.mkIf (cfg.paths != [ ]) {
    home.packages = [ cloneConfig ];
    home.activation.ducktapeCloneConfig = lib.hm.dag.entryAfter [ "writeBoundary" ] (
      lib.concatMapStringsSep "\n" (path: ''
        run ${cloneConfig}/bin/ducktape-clone-config apply-if-present ${lib.escapeShellArg path}
      '') cfg.paths
    );
  };
}
