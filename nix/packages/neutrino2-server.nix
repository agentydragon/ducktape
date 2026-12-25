# The packed GGUF needs the Inkling 2 Vulkan kernels from this llama.cpp 1.1.1 port.
{
  llama-cpp-vulkan,
  fetchFromGitHub,
  npmHooks,
  nodejs_latest,
}:
let
  port = fetchFromGitHub {
    owner = "danslo";
    repo = "neutrino2-vulkan";
    rev = "b2f73316b31148bb974b6c102c0ff1600ea58b9e";
    hash = "sha256-a6wmYnevHJgzWkoEY6yRy1euhlaWymRdr2h16KufDa8=";
  };
in
assert llama-cpp-vulkan.version == "1.1.1";
llama-cpp-vulkan.overrideAttrs (old: {
  pname = "neutrino2-vulkan-rugged";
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
  nativeBuildInputs = builtins.filter (
    p: p != npmHooks.npmConfigHook && p != nodejs_latest
  ) old.nativeBuildInputs;
  preConfigure = "";
  cmakeFlags = old.cmakeFlags ++ [
    "-DLLAMA_BUILD_UI=OFF"
    "-DLLAMA_USE_PREBUILT_UI=OFF"
  ];
})
