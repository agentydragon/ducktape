{
  lib,
  stdenv,
  autoPatchelfHook,
  fetchPypi,
  vulkan-loader,
  python314Packages,
}:
let
  litert-lm-api = python314Packages.buildPythonPackage rec {
    pname = "litert-lm-api";
    version = "0.20.0";
    format = "wheel";

    src = fetchPypi {
      pname = "litert_lm_api";
      inherit version format;
      dist = "py3";
      python = "py3";
      abi = "none";
      platform = "manylinux_2_27_x86_64";
      hash = "sha256-3x9X24OCWQEGhEUQs4pqbDCILOxVIjJmzNBBDN4HMKE=";
    };

    nativeBuildInputs = [ autoPatchelfHook ];
    buildInputs = [
      stdenv.cc.cc.lib
      vulkan-loader
    ];

    pythonImportsCheck = [ "litert_lm" ];

    meta = {
      description = "Python bindings for LiteRT-LM";
      homepage = "https://github.com/google-ai-edge/LiteRT-LM";
      license = lib.licenses.asl20;
      platforms = [ "x86_64-linux" ];
    };
  };

  litert-lm-builder = python314Packages.buildPythonPackage rec {
    pname = "litert-lm-builder";
    version = "0.20.0";
    format = "wheel";

    src = fetchPypi {
      pname = "litert_lm_builder";
      inherit version format;
      dist = "py3";
      python = "py3";
      abi = "none";
      platform = "any";
      hash = "sha256-zDmoF4/ogESThjdBVh+b8UNd6GLyiQIFlnWl4OIFWV4=";
    };

    propagatedBuildInputs = with python314Packages; [
      absl-py
      flatbuffers
      numpy
      protobuf
      tomli
    ];

    pythonImportsCheck = [ "litert_lm_builder" ];

    meta = {
      description = "Python tools for building and inspecting LiteRT-LM file formats";
      homepage = "https://github.com/google-ai-edge/LiteRT-LM";
      license = lib.licenses.asl20;
    };
  };
in
python314Packages.buildPythonApplication rec {
  pname = "litert-lm";
  version = "0.20.0";
  format = "wheel";

  src = fetchPypi {
    pname = "litert_lm";
    inherit version format;
    dist = "py3";
    python = "py3";
    abi = "none";
    platform = "any";
    hash = "sha256-k9cd7N/BJZBiZD5uvoi4wHMpSmIzYTlxufq2ACvn4kw=";
  };

  postInstall = ''
    patch -d "$out/${python314Packages.python.sitePackages}" -p1 \
      < ${./litert-lm-serve-speculative-decoding.patch}
  '';

  propagatedBuildInputs =
    (with python314Packages; [
      click
      huggingface-hub
      prompt-toolkit
      questionary
      typing-extensions
    ])
    ++ [
      litert-lm-api
      litert-lm-builder
    ];

  pythonImportsCheck = [
    "litert_lm_cli.main"
    "litert_lm_cli.commands.serve.module"
    "litert_lm_cli.commands.serve.util"
  ];

  doInstallCheck = true;
  installCheckPhase = ''
    runHook preInstallCheck
    PYTHONPATH="$out/${python314Packages.python.sitePackages}:$PYTHONPATH" \
      ${python314Packages.python.interpreter} ${./litert-lm-serve-check.py}
    runHook postInstallCheck
  '';

  # Dawn opens Vulkan with dlopen, which autoPatchelfHook cannot discover.
  makeWrapperArgs = [
    "--prefix"
    "LD_LIBRARY_PATH"
    ":"
    (lib.makeLibraryPath [ vulkan-loader ])
  ];

  meta = {
    description = "Command-line tool for LiteRT-LM";
    homepage = "https://github.com/google-ai-edge/LiteRT-LM";
    license = lib.licenses.asl20;
    mainProgram = "litert-lm";
    platforms = [ "x86_64-linux" ];
  };
}
