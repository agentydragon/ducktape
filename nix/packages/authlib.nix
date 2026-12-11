# The pinned nixpkgs revision carries 1.7.2; Plaid Spend needs a newer Authlib.
{
  lib,
  fetchurl,
  python3Packages,
}:
python3Packages.buildPythonPackage {
  pname = "authlib";
  version = "1.9.10";
  pyproject = true;

  src = fetchurl {
    url = "https://files.pythonhosted.org/packages/a9/7c/e1963d10d1d7203ca913a20e377893ec27489db27f5115f25ff50ef7b5bd/authlib-1.9.10.tar.gz";
    hash = "sha256-90U8Sj9ZdflMxVIjxNSP+cfY07Tj1yftJUntrrm4XVA=";
  };

  build-system = [ python3Packages.setuptools ];

  dependencies = with python3Packages; [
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
