# The Attic server image deployed as `attic-next` (cluster/cdk8s/nix_cache/attic.py): nixpkgs'
# attic-server with ./release-holds-in-task.patch. Unpatched, a large upload releases every chunk
# hold at once and starves the 10-connection database pool. Drop the patch once upstream has it.
#
# Same layout as upstream's `attic-server-image`, minus busybox: the JWT rotator and the bootstrap
# Job exec `atticadm` from PATH, and the probes are HTTP.
#
# Build: nix build .#attic-server-image
# Load:  docker load < result
{ pkgs }:
let
  attic-server = pkgs.attic-server.overrideAttrs (old: {
    patches = (old.patches or [ ]) ++ [ ./release-holds-in-task.patch ];
  });
in
pkgs.dockerTools.buildLayeredImage {
  name = "attic-server";
  tag = "latest";
  contents = [
    attic-server
    pkgs.dockerTools.fakeNss
  ];
  config = {
    Entrypoint = [ "/bin/atticd" ];
    Env = [ "SSL_CERT_FILE=${pkgs.cacert}/etc/ssl/certs/ca-bundle.crt" ];
  };
}
