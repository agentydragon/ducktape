# FastMCP 4 needs the v2 SDK and its separate mcp-types distribution.
{
  lib,
  buildPy3Wheel,
  python,
}:
buildPy3Wheel {
  pname = "mcp";
  version = "2.3.0";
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

  # The published wheel contains no test suite.
  doCheck = false;

  pythonImportsCheck = [
    "mcp"
    "mcp.shared.exceptions"
  ];

  meta = {
    description = "Model Context Protocol Python SDK";
    homepage = "https://github.com/modelcontextprotocol/python-sdk";
    license = lib.licenses.mit;
  };
}
