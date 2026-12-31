# The command-line tools of an agentplane box, as one list for every Environment backend: the Pod images
# (<tools_image.nix>, and the runner and build images on it) and the VM guest (<./vm.nix>). A tool
# added here reaches all of them. What a kind adds of its own stays with it: the Pod images their FHS
# bash, CA bundle and `agentplane` command, the guest its disk tools and harnesses.
pkgs: with pkgs; [
  coreutils
  findutils
  gnugrep
  gnused
  gawk
  diffutils
  gnupatch
  file
  less
  procps
  which
  gnutar
  gzip
  xz
  unzip

  curl
  git
  ripgrep
  jq
  openssl
  kubectl # Kubernetes access with the credential returned by the egress rules endpoint
  grpcurl # Agentplane RPCs beside `agentplane rpc`, including streaming ones (<../../cli/SPEC.md>)

  # FULL python3, never `python3Minimal`, whose missing `json`/`shutil` broke the Haku image's
  # scripts. nixpkgs marks it EXTERNALLY-MANAGED, so a run installs packages into a
  # `python3 -m venv`, whose ensurepip brings its own pip.
  python3
]
