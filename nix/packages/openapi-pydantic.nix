{
  lib,
  buildPy3Wheel,
  python,
}:
buildPy3Wheel {
  pname = "openapi-pydantic";
  version = "0.6.0";
  hash = "sha256-i9bVSKJQ2jfblvRhvNUrNGjog0rX1tsUsAprLrvRY6M=";

  dependencies = [ python.pkgs.pydantic ];

  # The published wheel contains no test suite.
  doCheck = false;
  pythonImportsCheck = [ "openapi_pydantic" ];

  meta = {
    description = "OpenAPI models for Pydantic";
    homepage = "https://github.com/mike-oakley/openapi-pydantic";
    license = lib.licenses.mit;
  };
}
