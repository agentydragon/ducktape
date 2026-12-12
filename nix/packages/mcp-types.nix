{
  lib,
  buildPy3Wheel,
  python,
}:
buildPy3Wheel {
  pname = "mcp-types";
  version = "2.3.0";
  hash = "sha256-lo79va7fqwatrkDTeKNDlfEJDFkh1L48nN4oOq922R0=";

  dependencies = with python.pkgs; [
    pydantic
    typing-extensions
  ];

  # The published wheel contains no test suite.
  doCheck = false;

  pythonImportsCheck = [ "mcp_types" ];

  meta = {
    description = "Pydantic type definitions for the Model Context Protocol SDK";
    homepage = "https://github.com/modelcontextprotocol/python-sdk";
    license = lib.licenses.mit;
  };
}
