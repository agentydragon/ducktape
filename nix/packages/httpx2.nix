# On Linux httpx2 requires exactly the matching httpcore2 transport.
{
  lib,
  buildPy3Wheel,
  python,
}:
let
  version = "2.17.0";
  sharedMeta = {
    homepage = "https://github.com/pydantic/httpx2";
    license = lib.licenses.bsd3;
  };
in
# Neither published wheel includes a test suite. Check imports for each.
rec {
  httpcore2 = buildPy3Wheel {
    pname = "httpcore2";
    inherit version;
    hash = "sha256-cuNnQxfl1r38TKXqUuSwUwKwsYX5Xuz7fdk5kjDFGm8=";

    dependencies = with python.pkgs; [
      h11
      truststore
    ];

    doCheck = false;

    pythonImportsCheck = [ "httpcore2" ];

    meta = sharedMeta // {
      description = "The next generation HTTP transport library (httpx2's backend)";
    };
  };

  httpx2 = buildPy3Wheel {
    pname = "httpx2";
    inherit version;
    hash = "sha256-Q0WpMjkUlqCCtlkp9yJg28nOXNLSG8so0A8FaZNabrE=";

    dependencies = with python.pkgs; [
      anyio
      httpcore2
      idna
      truststore
    ];

    doCheck = false;

    pythonImportsCheck = [ "httpx2" ];

    meta = sharedMeta // {
      description = "The next generation HTTP client";
    };
  };
}
