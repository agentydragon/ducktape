# Intel's prebuilt NPU "Compiler-In-Plugin" libraries for OpenVINO's intel_npu
# plugin. Upstream openvino (src/plugins/intel_npu/cmake/download_compiler_libs.cmake)
# downloads this same pinned archive mid-build when ENABLE_INTEL_NPU_COMPILER is
# set. Fetch it as a hash-pinned Nix derivation, then point OpenVINO at the
# extracted files so its build stays hermetic.
#
# Version/commit-sha/checksum must move together with whatever openvino version
# consumes them -- see PLUGIN_COMPILER_VERSION_* and PLUGIN_COMPILER_COMMIT_SHA
# in download_compiler_libs.cmake at the revision matching that openvino release
# (currently 2026.4.0: vcl 8.3.0, commit 4d68351).
{
  lib,
  stdenvNoCC,
  fetchurl,
}:
stdenvNoCC.mkDerivation {
  pname = "intel-npu-compiler-libs";
  version = "8.3.0-4d68351";

  src = fetchurl {
    url = "https://storage.openvinotoolkit.org/dependencies/thirdparty/linux/npu_compiler/npu_compiler_vcl_ubuntu_24_04-8_3_0-4d68351.tar.gz";
    sha256 = "1912d2668ee1835367326cb9d285b9d9dd290e6aef6dd7c5f2c4c3ad55b7e4d8";
  };

  # The archive has no single wrapping directory -- build_manifest.json, lib/,
  # etc. sit directly at its root -- so stdenv's unpacker can't guess a
  # sourceRoot to cd into ("unpacker produced multiple directories").
  sourceRoot = ".";

  # Prebuilt binaries; just stage the archive's own layout (build_manifest.json,
  # lib/*.so, ...) at $out so it matches what download_compiler_libs.cmake's
  # extracted-archive directory expects.
  dontBuild = true;
  installPhase = ''
    runHook preInstall
    mkdir -p "$out"
    cp -r ./* "$out/"
    runHook postInstall
  '';

  meta = {
    description = "Prebuilt Intel NPU compiler libraries for OpenVINO's intel_npu plugin (Compiler-In-Plugin)";
    homepage = "https://github.com/openvinotoolkit/openvino/tree/2026.4.0/src/plugins/intel_npu";
    license = lib.licenses.unfree;
    platforms = [ "x86_64-linux" ];
  };
}
