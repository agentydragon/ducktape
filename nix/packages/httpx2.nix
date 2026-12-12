# httpx2: the pydantic org's next-generation HTTP client (mcp-sdk v2 / fastmcp v4's
# unconditional base dependency, replacing plain httpx for their own internal use).
# The pinned nixpkgs package is older than this explicitly maintained version.
{
  lib,
  buildPy3Wheel,
  python,
}:
buildPy3Wheel {
  pname = "httpx2";
  version = "2.17.0";
  hash = "sha256-Q0WpMjkUlqCCtlkp9yJg28nOXNLSG8so0A8FaZNabrE=";

  dependencies = with python.pkgs; [
    anyio
    httpcore2
    idna
    truststore
  ];

  # The published wheel contains no test suite.
  doCheck = false;

  pythonImportsCheck = [ "httpx2" ];

  meta = {
    description = "The next generation HTTP client";
    homepage = "https://github.com/pydantic/httpx2";
    license = lib.licenses.bsd3;
  };
}
