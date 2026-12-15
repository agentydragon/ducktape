{
  artifacts,
  extension,
  lib,
  python314Packages,
  claudeApi,
  networkMonitor,
}:
let
  wheel = artifacts.aiquota;
in
python314Packages.buildPythonApplication {
  pname = "aiquota";
  version = "latest";
  format = "wheel";
  src = wheel;
  # SYNC: Match `ducktape-claude-api` in //aiquota:aiquota_wheel's `requires`.
  propagatedBuildInputs =
    with python314Packages;
    [
      atomicwrites
      dbus-fast
      httpx
      httpx-sse
      platformdirs
      pydantic
      typer
    ]
    ++ [
      claudeApi
      networkMonitor
    ];
  pythonImportsCheck = [ "aiquota.cli" ];
  doCheck = false;
  dontUsePytestCheck = true;

  preDistPhases = [ "aiquotaConsoleScriptsImportCheck" ];
  aiquotaConsoleScriptsImportCheck = ''
        export PYTHONPATH="$out/${python314Packages.python.sitePackages}:$PYTHONPATH"
        (cd "$out" && ${python314Packages.python.interpreter} -c '
    import importlib.metadata

    entry_points = [
        entry_point
        for entry_point in importlib.metadata.distribution("aiquota").entry_points
        if entry_point.group == "console_scripts"
    ]
    if not entry_points:
        raise RuntimeError("aiquota wheel has no console-script entry points")
    for entry_point in entry_points:
        entry_point.load()
    ')
  '';

  inherit (extension) nativeBuildInputs;
  postInstall = extension.install;

  passthru.extensionUuid = extension.uuid;

  meta = {
    description = "AI subscription quota tracker (CLI + GNOME Shell extension)";
    homepage = "https://github.com/agentydragon/ducktape";
    license = lib.licenses.agpl3Only;
    mainProgram = "aiquota";
  };
}
