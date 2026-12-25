# Settings shared by NixOS and Home Manager. Each profile chooses whether to
# run GC and whether it has credentials for the private caches.
let
  experimental-features = [
    "nix-command"
    "flakes"
    # Both system and user evaluation of nix/packages/gaffer.nix need
    # builtins.fetchClosure for drivefs and drivectl in pure mode.
    "fetch-closure"
  ];
in
{
  inherit experimental-features;

  gc = {
    automatic = true;
    dates = "weekly";
    # Suppress thousands of per-path deletion messages but keep the summary and warnings.
    options = "--delete-older-than 14d --quiet";
  };

  # NixOS provides cache.nixos.org and its key. Standalone homes need both.
  home = {
    inherit experimental-features;
    substituters = [ "https://cache.nixos.org/" ];
    trusted-public-keys = [
      "cache.nixos.org-1:6NCHdD59X431o0gWypbMrAURkbJ16ZPMQFGspcDShjY="
    ];
  };

  # The daemon and the user add these to their own defaults, with separate netrc files.
  attic = {
    substituters = [
      "https://cache.allegedly.works/main?priority=40"
      "https://cache.allegedly.works/gaffer?priority=40"
    ];
    # Key provenance and rotation: cluster/docs/nix_cache.md.
    trusted-public-keys = builtins.fromJSON (builtins.readFile ../attic-pubkeys.json);
  };
}
