# httpcore2: the low-level transport for httpx2 (pydantic org's http2/httpx successor).
# The pinned nixpkgs package is older than httpx2's required 2.17.0 transport.
{
  lib,
  buildPy3Wheel,
  python,
}:
buildPy3Wheel {
  pname = "httpcore2";
  version = "2.17.0";
  hash = "sha256-cuNnQxfl1r38TKXqUuSwUwKwsYX5Xuz7fdk5kjDFGm8=";

  dependencies = with python.pkgs; [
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
