# nixpkgs' `openvino` builds with ENABLE_INTEL_NPU=true (the NPU plugin/dispatcher)
# but never sets ENABLE_INTEL_NPU_COMPILER, so the plugin builds without a working
# compiler backend: src/plugins/intel_npu/CMakeLists.txt gates the actual compiler
# behind that separate flag. Force it on.
#
# With the flag on, src/plugins/intel_npu/cmake/download_compiler_libs.cmake needs
# two more things nixpkgs' sandboxed build can't give it directly:
#
# 1. It gates everything on `lsb_release -is`/`-rs` reporting literally "Ubuntu"
#    "22.04" or "24.04" before it does anything else. Nix's build sandbox isn't a
#    real Ubuntu install, so the real lsb_release call reports nothing matching
#    and the script silently skips the whole compiler-libs step ("different
#    Linux distribution ... skip downloading"). The postPatch below hardcodes
#    what lsb_release would have reported on the target platform (Ubuntu 24.04)
#    instead of touching the branch logic that follows it, so upstream's own
#    tested variable assignments (destination paths, the driver-to-plugin lib
#    rename) run unmodified -- only the two lsb_release calls are replaced.
#    sed, not substituteInPlace: Nix's indented ('' '') strings dedent the whole
#    block by its shallowest line, which would mangle a nested multi-line
#    literal that has to match the source file's own indentation exactly; a
#    whitespace-agnostic regex sidesteps that (CMake itself doesn't care about
#    indentation either way).
#
# 2. NPU_PLUGIN_COMPILER_ROOT tells OpenVINO to use the archive fetched by
#    npu-compiler-libs.nix instead of downloading inside the build sandbox.
#    Check its version and checksum against upstream's CMake file so an
#    OpenVINO update cannot silently use an incompatible compiler.
{
  lib,
  openvino,
  npu-compiler-libs,
}:
let
  compilerVersion = builtins.match "([0-9]+)\\.([0-9]+)\\.([0-9]+)-([0-9a-f]+)" npu-compiler-libs.version;
in
openvino.overrideAttrs (old: {
  cmakeFlags = old.cmakeFlags ++ [
    (lib.cmakeBool "ENABLE_INTEL_NPU_COMPILER" true)
    (lib.cmakeFeature "NPU_PLUGIN_COMPILER_ROOT" "${npu-compiler-libs}")
  ];
  postPatch = (old.postPatch or "") + ''
    sed -i \
      -e 's/^[[:space:]]*execute_process(COMMAND lsb_release -is OUTPUT_VARIABLE OS_NAME OUTPUT_STRIP_TRAILING_WHITESPACE)$/    set(OS_NAME "Ubuntu")/' \
      -e 's/^[[:space:]]*execute_process(COMMAND lsb_release -rs OUTPUT_VARIABLE OS_VERSION OUTPUT_STRIP_TRAILING_WHITESPACE)$/    set(OS_VERSION "24.04")/' \
      src/plugins/intel_npu/cmake/download_compiler_libs.cmake
    grep -q 'set(OS_NAME "Ubuntu")' src/plugins/intel_npu/cmake/download_compiler_libs.cmake
    grep -q 'set(OS_VERSION "24.04")' src/plugins/intel_npu/cmake/download_compiler_libs.cmake

    grep -F 'set(PLUGIN_COMPILER_VERSION_MAJOR ${builtins.elemAt compilerVersion 0})' src/plugins/intel_npu/cmake/download_compiler_libs.cmake
    grep -F 'set(PLUGIN_COMPILER_VERSION_MINOR ${builtins.elemAt compilerVersion 1})' src/plugins/intel_npu/cmake/download_compiler_libs.cmake
    grep -F 'set(PLUGIN_COMPILER_VERSION_PATCH ${builtins.elemAt compilerVersion 2})' src/plugins/intel_npu/cmake/download_compiler_libs.cmake
    grep -F 'set(PLUGIN_COMPILER_COMMIT_SHA ${builtins.elemAt compilerVersion 3})' src/plugins/intel_npu/cmake/download_compiler_libs.cmake
    grep -F 'set(PLUGIN_COMPILER_UBUNTU_24_04_CHECKSUM ${npu-compiler-libs.src.outputHash})' src/plugins/intel_npu/cmake/download_compiler_libs.cmake
  '';
})
