# The MCP SDK requires exactly the matching mcp-types distribution.
{
  lib,
  buildPy3Wheel,
  python,
}:
let
  version = "2.3.0";
  sharedMeta = {
    homepage = "https://github.com/modelcontextprotocol/python-sdk";
    license = lib.licenses.mit;
  };
in
# Neither published wheel includes a test suite. Check imports for each.
rec {
  mcp-types = buildPy3Wheel {
    pname = "mcp-types";
    inherit version;
    hash = "sha256-lo79va7fqwatrkDTeKNDlfEJDFkh1L48nN4oOq922R0=";

    dependencies = with python.pkgs; [
      pydantic
      typing-extensions
    ];

    doCheck = false;

    pythonImportsCheck = [ "mcp_types" ];

    meta = sharedMeta // {
      description = "Pydantic type definitions for the Model Context Protocol SDK";
    };
  };

  mcp = buildPy3Wheel {
    pname = "mcp";
    inherit version;
    hash = "sha256-3QxEwInRZFPorjGjh3oAVNeiMUyqqB9eBUG5sXNLI3c=";

    dependencies = with python.pkgs; [
      anyio
      httpx2
      jsonschema
      mcp-types
      opentelemetry-api
      pydantic
      pyjwt
      cryptography
      python-multipart
      sse-starlette
      starlette
      typing-extensions
      typing-inspection
      uvicorn

      # [cli] extra -- ducktape pins mcp[cli].
      python-dotenv
      typer
    ];

    doCheck = false;

    pythonImportsCheck = [
      "mcp"
      "mcp.shared.exceptions"
    ];

    meta = sharedMeta // {
      description = "Model Context Protocol Python SDK";
    };
  };
}
