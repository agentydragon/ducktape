# Required by fastmcp-slim's `server` extra (`fastmcp.server.dependencies` imports
# `CycleError`, added in 0.4.0). Stable nixpkgs ships 0.3.2; requirements_bazel.txt
# already pins 0.4.0 for the Bazel-built environment -- this override brings the Nix
# closure in line with it. A pure wheel with no dependencies, so no source build needed.
{
  lib,
  python314Packages,
  fetchurl,
}:
python314Packages.buildPythonPackage {
  pname = "uncalled-for";
  version = "0.6.4";
  format = "wheel";

  src = fetchurl {
    url = "https://files.pythonhosted.org/packages/eb/cd/e1ebea64d24b2a487d1d5954299814be0385cea4b8bd8ac8da2fb086a7b5/uncalled_for-0.6.4-py3-none-any.whl";
    hash = "sha256-QZZ8m1HWf1DpgzH+E3/k19YUNJjA2mZsS3bh8akP3NQ=";
  };

  # The published wheel contains no test suite.
  doCheck = false;

  pythonImportsCheck = [ "uncalled_for" ];

  meta = {
    description = "Cycle detection and call-graph utilities used by fastmcp's server dependency injection";
    homepage = "https://pypi.org/project/uncalled-for/";
    license = lib.licenses.mit;
  };
}
