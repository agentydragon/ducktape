# The pinned nixpkgs revision carries 1.7.2; Plaid Spend needs a newer Authlib.
{
  lib,
  buildPythonPackage,
  fetchPypi,
  setuptools,
  cryptography,
  joserfc,
}:
buildPythonPackage rec {
  pname = "authlib";
  version = "1.9.10";
  pyproject = true;

  src = fetchPypi {
    inherit pname version;
    hash = "sha256-90U8Sj9ZdflMxVIjxNSP+cfY07Tj1yftJUntrrm4XVA=";
  };

  build-system = [ setuptools ];

  dependencies = [
    cryptography
    joserfc
  ];

  # The published source archive contains no test suite.
  doCheck = false;

  pythonImportsCheck = [ "authlib" ];

  meta = {
    description = "Library for building OAuth and OpenID Connect servers";
    homepage = "https://github.com/lepture/authlib";
    license = lib.licenses.bsd3;
  };
}
