# The CLI and server live in fastmcp-slim. The metapackage ships separately at the same version.
{
  lib,
  buildPy3Wheel,
  python,
}:
let
  version = "4.2.6";

  fastmcp-slim = buildPy3Wheel {
    pname = "fastmcp-slim";
    inherit version;
    hash = "sha256-IPpn/ZcO+Aaqizh9tqTyqNb8NwBxhhackPBQzLO87AQ=";

    dependencies = with python.pkgs; [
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

  fastmcp = buildPy3Wheel {
    pname = "fastmcp";
    inherit version;
    hash = "sha256-gouLNPSwtGVu5+LN/EmYnjDWorSz0jT9MgP+G7NjJzQ=";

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
