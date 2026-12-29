{
  artifacts,
  lib,
  pkgs,
}:
pkgs.stdenv.mkDerivation {
  pname = "bb";
  # CLEANUP(added 2026-12-29): Our own build from third_party/bb, buildbuddy
  #   master 6f32c59 (includes buildbuddy#14097, the `bb remote` log-stream
  #   reset fix tracked in #13270). Revert the version and the artifact-pins.json
  #   url to the stock buildbuddy-io/bazel release, and delete third_party/bb +
  #   .github/workflows/bb-unreleased.yml, once a bb CLI release > 5.0.518 has it.
  version = "5.0.518-6f32c59";
  src = artifacts.bb;
  dontUnpack = true;
  installPhase = ''
    mkdir -p $out/bin
    cp $src $out/bin/bb
    chmod +x $out/bin/bb
  '';
  meta = {
    description = "BuildBuddy CLI (remote bazel, etc.)";
    homepage = "https://github.com/buildbuddy-io/bazel";
    license = lib.licenses.mit;
    mainProgram = "bb";
    platforms = [ "x86_64-linux" ];
  };
}
