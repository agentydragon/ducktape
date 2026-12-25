{
  artifacts,
  aiquota,
  extension,
  lib,
  pkgs,
  python314Packages,
  networkMonitor,
}:
let
  # The pinned nixpkgs has 0.7, while the CLI uses the 1.0 scaling API.
  sparklineLibrary = python314Packages.buildPy3Wheel {
    pname = "sparklines";
    version = "1.0.0";
    hash = "sha256-bT0s162VWwccPwq8teBGYsZcxRqyhzQu0mAvO5VXYDM=";
    propagatedBuildInputs = [ python314Packages.termcolor ];
    pythonImportsCheck = [ "sparklines" ];
  };
in
python314Packages.buildPythonApplication {
  pname = "dashboard-desktop";
  version = "0.1.0";
  format = "wheel";
  src = artifacts."dashboard-desktop";

  propagatedBuildInputs = with python314Packages; [
    aiquota
    rich
    typer
    aiohttp
    authlib
    babel
    dbus-fast
    httpx
    httpx-sse
    httpx2
    platformdirs
    pydantic
    pyyaml
    networkMonitor
    sparklineLibrary
  ];
  pythonImportsCheck = [
    "finance.plaid.spend.desktop.cli"
    "dashboard.desktop.cli"
    "dashboard.desktop.daemon"
    "dashboard.desktop.quota"
    "util.network_monitor"
  ];
  doCheck = true;
  installCheckPhase = ''
    for command in dashboard dashboard-daemon aiquota plaid-spend; do
      "$out/bin/$command" --help >/dev/null
    done
  '';
  dontUsePytestCheck = true;

  nativeBuildInputs = [ pkgs.makeWrapper ] ++ extension.nativeBuildInputs;
  postInstall = extension.install + ''
    wrapProgram "$out/bin/dashboard-daemon" \
      --prefix PATH : ${
        lib.makeBinPath [
          pkgs.libsecret
          pkgs.xdg-utils
        ]
      }
  '';

  passthru.extensionUuid = extension.uuid;

  meta = {
    description = "Personal dashboard for AI quotas and spending";
    homepage = "https://github.com/agentydragon/ducktape";
    license = lib.licenses.agpl3Only;
    mainProgram = "dashboard";
    platforms = lib.platforms.linux;
  };
}
