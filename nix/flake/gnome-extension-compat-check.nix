{
  pkgs,
  packages,
  artifacts,
}:
let
  # A version absent from both published archives proves the host policy adds it.
  futurePkgs = pkgs // {
    gnome-shell = {
      version = "999.0";
    };
  };
  aiquota = packages.aiquota.override { pkgs = futurePkgs; };
  plaidSpend = packages.plaid-spend-desktop.override { pkgs = futurePkgs; };
in
pkgs.runCommand "gnome-extension-compat-check"
  {
    nativeBuildInputs = [
      pkgs.jq
      pkgs.unzip
    ];
  }
  ''
    check_metadata() {
      unzip -p "$1" metadata.json > original.json
      jq -e --slurpfile original original.json \
        '($original[0]["shell-version"] | index("999")) == null and
         .["shell-version"] == ($original[0]["shell-version"] + ["999"])' "$2" >/dev/null
    }
    check_metadata ${artifacts.aiquota-extension} \
      ${aiquota}/share/gnome-shell/extensions/aiquota@allegedly.works/metadata.json
    check_metadata ${artifacts.plaid-spend-desktop-extension} \
      ${plaidSpend}/share/gnome-shell/extensions/plaid-spend@allegedly.works/metadata.json
    touch "$out"
  ''
