# FastMCP server dependency injection imports CycleError, added in 0.4.0.
{
  lib,
  buildPy3Wheel,
}:
buildPy3Wheel {
  pname = "uncalled-for";
  version = "0.6.4";
  hash = "sha256-QZZ8m1HWf1DpgzH+E3/k19YUNJjA2mZsS3bh8akP3NQ=";

  # The published wheel contains no test suite.
  doCheck = false;

  pythonImportsCheck = [ "uncalled_for" ];

  meta = {
    description = "Cycle detection and call-graph utilities used by fastmcp's server dependency injection";
    homepage = "https://pypi.org/project/uncalled-for/";
    license = lib.licenses.mit;
  };
}
