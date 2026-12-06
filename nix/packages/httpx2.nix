# httpx2: the pydantic org's next-generation HTTP client (mcp-sdk v2 / fastmcp v4's
# unconditional base dependency, replacing plain httpx for their own internal use).
# The pinned nixpkgs package is older than this explicitly maintained version.
{
  lib,
  python3Packages,
  fetchurl,
}:
python3Packages.buildPythonPackage rec {
  pname = "httpx2";
  version = "2.17.0";
  format = "wheel";

  src = fetchurl {
    url = "https://files.pythonhosted.org/packages/a6/3c/6112b7c372a84a332db85f208ba31fccf9287d6ca67d6107c454e00ba4f3/httpx2-2.17.0-py3-none-any.whl";
    hash = "sha256-Q0WpMjkUlqCCtlkp9yJg28nOXNLSG8so0A8FaZNabrE=";
  };

  dependencies = with python3Packages; [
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
