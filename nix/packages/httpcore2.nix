# httpcore2: the low-level transport for httpx2 (pydantic org's http2/httpx successor).
# The pinned nixpkgs package is older than httpx2's required 2.17.0 transport.
{
  lib,
  python3Packages,
  fetchurl,
}:
python3Packages.buildPythonPackage rec {
  pname = "httpcore2";
  version = "2.17.0";
  format = "wheel";

  src = fetchurl {
    url = "https://files.pythonhosted.org/packages/ec/0b/617a09b1d9c80717d1ab0c48184504504fa39ec784ee070b0f4aa2107f0a/httpcore2-2.17.0-py3-none-any.whl";
    hash = "sha256-cuNnQxfl1r38TKXqUuSwUwKwsYX5Xuz7fdk5kjDFGm8=";
  };

  dependencies = with python3Packages; [
    h11
    truststore
  ];

  # The published wheel contains no test suite.
  doCheck = false;

  pythonImportsCheck = [ "httpcore2" ];

  meta = {
    description = "The next generation HTTP transport library (httpx2's backend)";
    homepage = "https://github.com/pydantic/httpx2";
    license = lib.licenses.bsd3;
  };
}
