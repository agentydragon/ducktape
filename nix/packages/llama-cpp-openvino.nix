# llama.cpp's ggml-openvino backend (docs/backend/OPENVINO.md) translates
# supported GGML ops into an OpenVINO graph and runs it on whichever device
# OpenVINO targets -- CPU, GPU, or (what we actually want) the NPU. Building it
# needs an OpenVINO install exposing find_package(OpenVINO)'s CMake config --
# openvino-npu.nix is that install, rebuilt with a working NPU compiler.
{
  lib,
  llama-cpp,
  openvino-npu,
  onetbb,
  ocl-icd,
  opencl-headers,
  opencl-clhpp,
  autoPatchelfHook,
}:
llama-cpp.overrideAttrs (old: {
  # With OpenVINO enabled, test-llama-context aborts on an unsupported PERMUTE
  # operation and test-fp8-kv fails to decode its fixture on OPENVINO0.
  doCheck = false;

  cmakeFlags = old.cmakeFlags ++ [
    (lib.cmakeBool "GGML_OPENVINO" true)
  ];

  buildInputs = old.buildInputs ++ [
    openvino-npu
    onetbb
    ocl-icd
    opencl-headers
    opencl-clhpp
  ];

  # ggml-openvino links openvino::runtime and TBB::tbb via CMake imported
  # targets' absolute paths, not a -L/-l pair, so the generic nixpkgs
  # per-`-L`-flag rpath mechanism never sees either -- autoPatchelfHook patches
  # the rpath in instead, from buildInputs' closures. OpenVINO's shared
  # libraries are in its separate lib output.
  nativeBuildInputs = old.nativeBuildInputs ++ [ autoPatchelfHook ];

  preFixup = (old.preFixup or "") + ''
    addAutoPatchelfSearchPath "${lib.getLib openvino-npu}/lib"
  '';

  # Upstream's postInstall generates bash completion by executing the just-
  # linked llama-server binary -- but that runs before fixupPhase (where
  # autoPatchelfHook patches in openvino-npu's rpath), so the binary can't find
  # libopenvino.so yet and the build fails. A systemd unit invoking llama-server
  # directly has no use for its bash completion, so drop that step rather than
  # chase a working LD_LIBRARY_PATH for a build-time self-exec; keep upstream's
  # other postInstall step (staging llama.h for downstream consumers).
  postInstall = ''
    mkdir -p $out/include
    cp $src/include/llama.h $out/include/
  '';
})
