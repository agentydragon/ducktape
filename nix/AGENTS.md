@README.md

- Third-party test failures or flakes: disable the package's Nix test suite
  (`doCheck = false`), rather than patching tests or excluding individual cases.
  Comment briefly on the observed failure and its cause. Keep build and import
  checks enabled. Disable only for an observed current failure; reassess when the
  package or build environment changes and re-enable the suite once fixed.
