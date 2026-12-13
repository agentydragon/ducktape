{
  lib,
  stdenvNoCC,
  fetchurl,
}:
let
  version = "0.177.1";
  platforms = {
    x86_64-linux = {
      arch = "x64";
      triple = "x86_64-unknown-linux-musl";
      hash = "sha512-Mc+UOWLJuphmX1b19+VbfEF1nGslYIhrI5Rpn69LRFDmadZiC3GyfcV76y7VbT/7mh8/Kvkz9RRvtkceho5VGQ==";
    };
    aarch64-linux = {
      arch = "arm64";
      triple = "aarch64-unknown-linux-musl";
      hash = "sha512-R9GrySDMC4AgfeBUp+bMJMOfxUVwXbIQukNxUbMmnM2g5A/+PxcirrrprxXmSSeWXPWET3m4DHSddtVyJMlnyw==";
    };
  };
  platform = platforms.${stdenvNoCC.hostPlatform.system};
in
stdenvNoCC.mkDerivation {
  pname = "codex-cli";
  inherit version;
  src = fetchurl {
    url = "https://registry.npmjs.org/@openai/codex/-/codex-${version}-linux-${platform.arch}.tgz";
    inherit (platform) hash;
  };
  installPhase = ''
    runHook preInstall
    mkdir -p "$out/lib/codex" "$out/bin"
    cp -r vendor/${platform.triple}/. "$out/lib/codex/"
    ln -s "$out/lib/codex/bin/codex" "$out/bin/codex"
    runHook postInstall
  '';
  meta = {
    description = "OpenAI Codex CLI";
    homepage = "https://github.com/openai/codex";
    license = lib.licenses.asl20;
    platforms = builtins.attrNames platforms;
    mainProgram = "codex";
  };
}
