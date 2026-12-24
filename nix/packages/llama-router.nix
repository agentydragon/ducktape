# Pin the standalone Arc server until nixpkgs picks up the Vulkan prefill
# improvements measured on Rugged. Keep nixpkgs' compiler and backend flags.
{
  lib,
  llama-cpp,
  fetchFromGitHub,
  fetchurl,
  runCommand,
}:
let
  build = "13676";
  commit = "d5a02350c";
  # b13676 builds its own Shaderc. Mirror ggml's sources.json locally to
  # avoid import-from-derivation and verify the copy when building.
  shadercManifest = ./llama-router-shaderc.json;
  archives = lib.mapAttrs (_: fetchurl) (lib.importJSON shadercManifest);
  shadercSources = runCommand "llama-router-shaderc-sources" { } ''
    unpack() {
      mkdir -p "$2"
      tar xzf "$1" --strip-components=1 -C "$2"
    }
    unpack ${archives.shaderc} "$out"
    unpack ${archives.glslang} "$out/third_party/glslang"
    unpack ${archives.spirv-tools} "$out/third_party/spirv-tools"
    unpack ${archives.spirv-headers} "$out/third_party/spirv-headers"
  '';
in
(llama-cpp.override { vulkanSupport = true; }).overrideAttrs (
  final: prev: {
    version = "b${build}";
    src = fetchFromGitHub {
      owner = "ggml-org";
      repo = "llama.cpp";
      tag = final.version;
      hash = "sha256-ust2CZKIOjSvtOjlnlH4XtkqCCRWe4Luh9EucDI8cC4=";
    };
    npmDepsHash = "sha256-DTRhawes52okfj8z8F5fhrU7KeAOUoxyAcb1xaaRyiw=";

    # The nixpkgs derivation closes over its own build number and commit.
    # Use the pinned release in both the web UI and the server's build info.
    preConfigure = ''
      cmp ${shadercManifest} ggml/src/ggml-vulkan/cmake/shaderc/sources.json
      pushd ${final.npmRoot}
      LLAMA_BUILD_NUMBER=${build} npm run build
      popd
    '';
    cmakeFlags =
      builtins.filter (
        flag: !(lib.hasPrefix "-DLLAMA_BUILD_NUMBER" flag || lib.hasPrefix "-DLLAMA_BUILD_COMMIT" flag)
      ) prev.cmakeFlags
      ++ [
        (lib.cmakeFeature "GGML_VULKAN_SHADERC_SOURCE_DIR" "${shadercSources}")
        (lib.cmakeFeature "LLAMA_BUILD_NUMBER" build)
        (lib.cmakeFeature "LLAMA_BUILD_COMMIT" commit)
      ];
  }
)
