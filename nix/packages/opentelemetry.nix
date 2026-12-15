# The SDK requires the matching API plus a separately versioned conventions release.
{
  lib,
  buildPy3Wheel,
  typing-extensions,
}:
let
  version = "1.45.3";
  packageMeta = pname: {
    description = "OpenTelemetry Python ${pname}";
    homepage = "https://opentelemetry.io/";
    license = lib.licenses.asl20;
  };
in
rec {
  opentelemetry-api = buildPy3Wheel rec {
    pname = "opentelemetry-api";
    inherit version;
    hash = "sha256-e5/Kv9/aUWdEbKqGZB8IWRX8HrfqnL0jA4yGH2o8Ar8=";
    dependencies = [ typing-extensions ];
    pythonImportsCheck = [ "opentelemetry.trace" ];
    meta = packageMeta pname;
  };
  opentelemetry-semantic-conventions = buildPy3Wheel rec {
    pname = "opentelemetry-semantic-conventions";
    version = "0.66b3";
    hash = "sha256-Se/aXJLeI+pOS1Iwfskg7rvKtbd6GwNjITcfWm918AU=";
    dependencies = [
      opentelemetry-api
      typing-extensions
    ];
    pythonImportsCheck = [ "opentelemetry.semconv" ];
    meta = packageMeta pname;
  };
  opentelemetry-sdk = buildPy3Wheel rec {
    pname = "opentelemetry-sdk";
    inherit version;
    hash = "sha256-DWtLvNvJ7ywb2l38vdelfpp9LtNjGOMax99Iv7RvI10=";
    dependencies = [
      opentelemetry-api
      opentelemetry-semantic-conventions
      typing-extensions
    ];
    pythonImportsCheck = [ "opentelemetry.sdk.trace" ];
    meta = packageMeta pname;
  };
}
