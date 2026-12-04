# Keep the SDK and semantic conventions aligned with the API's exact version.
{
  lib,
  python314Packages,
  fetchurl,
}:
let
  mkWheel =
    {
      pname,
      version,
      url,
      hash,
      dependencies,
      imports,
    }:
    python314Packages.buildPythonPackage {
      inherit pname version dependencies;
      format = "wheel";
      src = fetchurl { inherit url hash; };
      pythonImportsCheck = imports;
      meta = {
        description = "OpenTelemetry Python ${pname}";
        homepage = "https://opentelemetry.io/";
        license = lib.licenses.asl20;
      };
    };
in
rec {
  opentelemetry-api = mkWheel {
    pname = "opentelemetry-api";
    version = "1.45.3";
    url = "https://files.pythonhosted.org/packages/47/20/9cae605f31522831fdda12161c543b011295177d5179dcf48b3f3d89913c/opentelemetry_api-1.45.3-py3-none-any.whl";
    hash = "sha256-e5/Kv9/aUWdEbKqGZB8IWRX8HrfqnL0jA4yGH2o8Ar8=";
    dependencies = [ python314Packages.typing-extensions ];
    imports = [ "opentelemetry.trace" ];
  };
  opentelemetry-semantic-conventions = mkWheel {
    pname = "opentelemetry-semantic-conventions";
    version = "0.66b3";
    url = "https://files.pythonhosted.org/packages/56/02/93ab0d1dafa60c7bb240cfe9db479e7052c189b191c8fdc70c247597485c/opentelemetry_semantic_conventions-0.66b3-py3-none-any.whl";
    hash = "sha256-Se/aXJLeI+pOS1Iwfskg7rvKtbd6GwNjITcfWm918AU=";
    dependencies = [
      opentelemetry-api
      python314Packages.typing-extensions
    ];
    imports = [ "opentelemetry.semconv" ];
  };
  opentelemetry-sdk = mkWheel {
    pname = "opentelemetry-sdk";
    version = "1.45.3";
    url = "https://files.pythonhosted.org/packages/d9/fd/d45ab29637b44757ff70e0d2fdef69e08fb356ad194b1021dfec7eee53f6/opentelemetry_sdk-1.45.3-py3-none-any.whl";
    hash = "sha256-DWtLvNvJ7ywb2l38vdelfpp9LtNjGOMax99Iv7RvI10=";
    dependencies = [
      opentelemetry-api
      opentelemetry-semantic-conventions
      python314Packages.typing-extensions
    ];
    imports = [ "opentelemetry.sdk.trace" ];
  };
}
