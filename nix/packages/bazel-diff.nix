{
  pkgs,
  lib,
}:
let
  version = "81.1.0";
  releases = {
    x86_64-linux = {
      arch = "amd64";
      hash = "sha256-Sfz0VJEkDrQUUD9D/aZz/7MQsFBD2/UrYp+WuxpXFR4=";
    };
    aarch64-linux = {
      arch = "arm64";
      hash = "sha256-qvEveHL09rrhxZljZGUlILMl/FzZJ5mkLZDENIkJh9o=";
    };
  };
  release = releases.${pkgs.stdenv.hostPlatform.system};
in
pkgs.stdenvNoCC.mkDerivation {
  pname = "bazel-diff";
  inherit version;
  src = pkgs.fetchurl {
    url = "https://github.com/Tinder/bazel-diff/releases/download/v${version}/bazel-diff-rust-linux-${release.arch}";
    inherit (release) hash;
  };
  dontUnpack = true;
  installPhase = ''
    runHook preInstall
    install -Dm755 "$src" "$out/bin/bazel-diff"
    runHook postInstall
  '';
  meta = {
    description = "Merkle-hash based Bazel target diff (query, not cquery)";
    homepage = "https://github.com/Tinder/bazel-diff";
    license = lib.licenses.bsd3;
    mainProgram = "bazel-diff";
    platforms = builtins.attrNames releases;
  };
}
