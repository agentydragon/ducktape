@README.md

- Third-party test failures or flakes: disable the package's Nix test suite
  (`doCheck = false`), rather than patching tests or excluding individual cases.
  Keep build and import checks enabled.
