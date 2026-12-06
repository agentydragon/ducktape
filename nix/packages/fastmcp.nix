# FastMCP 4.x is split into a dependency-bearing implementation distribution
# (`fastmcp-slim`) and a root metapackage (`fastmcp`), each published as its own wheel
# from the same PyPI release -- fetching both at the same pinned version keeps them
# from drifting without needing a from-source build.
{
  lib,
  python314Packages,
  griffelib,
  py-key-value-aio,
  uncalled-for,
  fetchurl,
}:
let
  version = "4.2.6";

  fastmcp-slim = python314Packages.buildPythonPackage {
    pname = "fastmcp-slim";
    inherit version;
    format = "wheel";

    src = fetchurl {
      url = "https://files.pythonhosted.org/packages/fd/dc/6291c289871ffeddf7c4de32adb59cfa436b552d30c2c8fc0a1ee245971b/fastmcp_slim-4.2.6-py3-none-any.whl";
      hash = "sha256-IPpn/ZcO+Aaqizh9tqTyqNb8NwBxhhackPBQzLO87AQ=";
    };

    dependencies =
      (with python314Packages; [
        # Base dependencies.
        email-validator
        platformdirs
        pydantic
        pydantic-settings
        python-dotenv
        rich
        typing-extensions

        exceptiongroup
        httpx2
        mcp
        mcp-types
        opentelemetry-api
        starlette

        certifi
        cyclopts
        jsonref
        jsonschema
        jsonschema-path
        joserfc
        openapi-pydantic
        packaging
        pyperclip
        python-multipart
        pyyaml
        uvicorn
        watchfiles
        websockets
      ])
      ++ [
        griffelib
        py-key-value-aio
        uncalled-for
      ];

    # The published wheel contains no test suite.
    doCheck = false;

    pythonImportsCheck = [
      "fastmcp"
      "fastmcp.server.auth.oidc_proxy"
      "fastmcp.server.auth.providers.jwt"
    ];

    meta = {
      description = "Dependency-slim FastMCP implementation with client and server support";
      homepage = "https://github.com/PrefectHQ/fastmcp";
      license = lib.licenses.asl20;
      mainProgram = "fastmcp";
    };
  };

  fastmcp = python314Packages.buildPythonPackage {
    pname = "fastmcp";
    inherit version;
    format = "wheel";

    src = fetchurl {
      url = "https://files.pythonhosted.org/packages/dd/58/03a235d1c9f01f076d9f5093c31826946de357d85673d0fdec9879ecbadd/fastmcp-4.2.6-py3-none-any.whl";
      hash = "sha256-gouLNPSwtGVu5+LN/EmYnjDWorSz0jT9MgP+G7NjJzQ=";
    };

    dependencies = [ fastmcp-slim ];

    # The published wheel contains no test suite.
    doCheck = false;

    pythonImportsCheck = [ "fastmcp" ];

    meta = {
      description = "Fast Pythonic way to build MCP servers and clients";
      homepage = "https://github.com/PrefectHQ/fastmcp";
      license = lib.licenses.asl20;
    };
  };
in
{
  inherit fastmcp fastmcp-slim;
}
