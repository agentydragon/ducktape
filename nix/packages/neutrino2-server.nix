# The packed GGUF needs the Inkling 2 Vulkan kernels from this llama.cpp port. Its patches apply to
# v1.1.1, so the source stays there while nixpkgs' recipe moves on.
{
  lib,
  llama-cpp-vulkan,
  fetchFromGitHub,
  npmHooks,
  nodejs_latest,
  shaderc,
}:
let
  port = fetchFromGitHub {
    owner = "danslo";
    repo = "neutrino2-vulkan";
    rev = "b2f73316b31148bb974b6c102c0ff1600ea58b9e";
    hash = "sha256-a6wmYnevHJgzWkoEY6yRy1euhlaWymRdr2h16KufDa8=";
  };
in
llama-cpp-vulkan.overrideAttrs (old: {
  pname = "neutrino2-vulkan-rugged";
  version = "1.1.1";
  src = fetchFromGitHub {
    owner = "ggml-org";
    repo = "llama.cpp";
    tag = "v1.1.1";
    hash = "sha256-TbaztJwADE4M3BsdAQ/tz44UuzHWDRU6uWZWInzjgLw=";
  };
  patches =
    (old.patches or [ ])
    ++ map (file: "${port}/patches/${file}.patch") [
      "llama.cpp-neutrino2"
      "opt-1-merged-ops"
      "opt-2-expert-shader"
      "opt-3-native-bits"
      "opt-4-merged-bias"
      "opt-5-decoder"
      "opt-6-control-gates"
      "opt-7-parallel-attention"
      "opt-8-cache-lines"
      "opt-9-submissions"
      "opt-10-small-batches"
      "draft-head"
    ];
  # Only the router needs a web UI.
  npmDeps = null;
  # v1.1.1 compiles its shaders with `glslc`; nixpkgs' newer recipe builds Shaderc from source.
  nativeBuildInputs = [
    shaderc
  ]
  ++ builtins.filter (p: p != npmHooks.npmConfigHook && p != nodejs_latest) old.nativeBuildInputs;
  preConfigure = "";
  cmakeFlags =
    builtins.filter (
      flag:
      !(lib.any (name: lib.hasPrefix "-D${name}:" flag) [
        "GGML_VULKAN_SHADERC_SOURCE_DIR"
        "LLAMA_BUILD_COMMIT"
        "LLAMA_BUILD_NUMBER"
      ])
    ) old.cmakeFlags
    ++ [
      (lib.cmakeFeature "LLAMA_BUILD_NUMBER" "12977")
      (lib.cmakeFeature "LLAMA_BUILD_COMMIT" "1579b02")
      "-DLLAMA_BUILD_UI=OFF"
      "-DLLAMA_USE_PREBUILT_UI=OFF"
    ];
})
