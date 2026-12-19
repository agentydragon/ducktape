# `agentplane-buf lint|breaking` pre-commit hooks for the Agentplane protos (devinfra/precommit/agentplane_buf.sh).
# Imported protos come from the archives Bazel uses, so the hook needs no buf.build access.
{
  buf,
  coreutils,
  fetchurl,
  git,
  gnugrep,
  gnutar,
  runCommand,
  unzip,
  writeShellApplication,
}:
let
  # Must equal the `bazel_dep` versions in MODULE.bazel; the hook checks. URLs and hashes are the
  # Bazel Central Registry's `source.json` for each version.
  protovalidateVersion = "1.3.0";
  googleapisVersion = "0.0.0-20261103-57aa4dbc";
  googleapisCommit = "57aa4dbce5d23b2115b2732b10dcb7ddc8e8698d";
  protovalidate = fetchurl {
    url = "https://github.com/bufbuild/protovalidate/releases/download/v${protovalidateVersion}/protovalidate-${protovalidateVersion}.tar.gz";
    hash = "sha256-BXuP7HmJl75djzy5DXWOpphhWQwf//pnHSNxCxlymJ8=";
  };
  googleapis = fetchurl {
    url = "https://github.com/googleapis/googleapis/archive/${googleapisCommit}.zip";
    hash = "sha256-UWuRBHj4aSAg2YSdWoUTk1RZR9Aohyp8kXuG/qszOtc=";
  };
  # One buf module root each. googleapis keeps only the top-level `google/{api,rpc}` files Agentplane
  # imports from; its subdirectories import packages outside this subset.
  protos = runCommand "agentplane-buf-deps" { nativeBuildInputs = [ unzip ]; } ''
    mkdir -p $out/protovalidate $out/googleapis/google/{api,rpc}
    tar -xzf ${protovalidate} --strip-components=3 -C $out/protovalidate \
      protovalidate-${protovalidateVersion}/proto/protovalidate
    unzip -q ${googleapis} 'googleapis-${googleapisCommit}/google/api/*.proto' \
      'googleapis-${googleapisCommit}/google/rpc/*.proto' -x '*/*/*/*/*'
    cp googleapis-${googleapisCommit}/google/api/*.proto $out/googleapis/google/api/
    cp googleapis-${googleapisCommit}/google/rpc/*.proto $out/googleapis/google/rpc/
  '';
in
writeShellApplication {
  name = "agentplane-buf";
  runtimeInputs = [
    buf
    coreutils
    git
    gnugrep
    gnutar
  ];
  runtimeEnv = {
    BUF_DEPS = protos;
    PROTOVALIDATE_VERSION = protovalidateVersion;
    GOOGLEAPIS_VERSION = googleapisVersion;
  };
  text = builtins.readFile ../../devinfra/precommit/agentplane_buf.sh;
}
