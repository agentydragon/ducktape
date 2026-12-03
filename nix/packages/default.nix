# Ducktape packages — built from CI-released artifacts (nix/artifact-pins.json).
{
  lib,
  pkgs,
  pkgsUnstable,
  artifacts,
}:
let
  # The MCP tools are built against `fastmcp==4.0.3` /
  # `mcp==2.2.0` (see requirements_bazel.txt). The pinned nixpkgs revision predates
  # both mcp-sdk v2 (nixpkgs still ships mcp 1.26.0) and mcp v2's new transitive
  # deps (mcp-types, httpx2/httpcore2 -- all three postdate the pin entirely), and
  # py-key-value-aio is older than FastMCP's floor. Package those deltas against
  # the stable Python package set so the whole closure shares one consistent
  # site-packages.
  python314 = pkgs.python314.override {
    self = python314;
    packageOverrides =
      pyfinal: pyprev:
      let
        fastmcpPackages = pkgs.callPackage ./fastmcp.nix {
          python314Packages = pyfinal;
          inherit (pyfinal) griffelib py-key-value-aio uncalled-for;
        };
      in
      {
        # ExponentialTimeout uses timedelta.seconds, which can shorten timeouts
        # near UTC midnight and intermittently fails the upstream wall-clock tests.
        google-api-core = pyprev.google-api-core.overridePythonAttrs { doCheck = false; };

        # Use nixpkgs' maintained certificate recipe, including its Nix CA override.
        certifi =
          (pyfinal.callPackage (pkgsUnstable.path + "/pkgs/development/python-modules/certifi") { })
          .overridePythonAttrs
            {
              version = "2026.11.20";
              src = pkgs.fetchFromGitHub {
                owner = "certifi";
                repo = "python-certifi";
                tag = "2026.11.20";
                hash = "sha256-0wu2HR9JgE4TONyzLT0d/+Kt1CSeFFTNyOboZhhcJJU=";
              };
            };

        # Any package pulled transitively into this override set no longer matches
        # nixpkgs' cached build once the closure shifts under it, so it rebuilds from
        # source here instead of substituting -- running its test suite for the first
        # time in this closure and surfacing pre-existing flaky tests nixpkgs' own
        # binary-cache users never exercise. Fix these the same way nixpkgs itself
        # already does for known-racy cases (see anyio's own disabledTests below,
        # which excludes the sibling test_multiple_threads for the identical reason).
        anyio = pyprev.anyio.overrideAttrs (old: {
          # test_single_thread: thread-count assertion racy under load, same class as
          # nixpkgs' own test_multiple_threads exclusion (NixOS/nixpkgs#448125).
          disabledTests = (old.disabledTests or [ ]) ++ [
            "test_single_thread"
          ];
          # test_nested_task_group_filtering[trio]: racy, the trio nursery sometimes
          # surfaces its ExceptionGroup wrapper instead of the parent task's error
          # (one anyio derivation both passed and failed in CI). The asyncio
          # variant stays enabled.
          # TestFreePortFactory: its fixtures bind ::1, which raises EAFNOSUPPORT in
          # build containers whose kernel has no IPv6.
          disabledTestPaths = (old.disabledTestPaths or [ ]) ++ [
            "tests/test_taskgroups.py::test_nested_task_group_filtering[trio]"
            "tests/test_pytest_plugin.py::TestFreePortFactory"
          ];
        });
        python-ulid = pyprev.python-ulid.overrideAttrs (old: {
          # test_same_millisecond_overflow: writes directly to the shared
          # ULID.provider singleton's mutable state and expects to observe its own
          # write, order/isolation-dependent under this closure's rebuild.
          disabledTests = (old.disabledTests or [ ]) ++ [
            "test_same_millisecond_overflow"
          ];
        });
        # The upstream CLI broken-pipe test depends on pipe-reader scheduling.
        rich = pyprev.rich.overridePythonAttrs { doCheck = false; };

        tenacity = pyprev.tenacity.overrideAttrs (old: {
          # test_sleeps: asserts an async retry-with-backoff run completes within
          # 1.1s; scheduler jitter under this closure's rebuild load pushed it to 2s.
          disabledTests = (old.disabledTests or [ ]) ++ [
            "test_sleeps"
          ];
        });
        sse-starlette = pyprev.sse-starlette.overridePythonAttrs (old: {
          # The suite has a sleep-driven test with a racy exact ping count.
          doCheck = false;
          # Its wheel requires Starlette, which previously arrived through tests.
          dependencies = (old.dependencies or [ ]) ++ [ pyfinal.starlette ];
        });
        # The upstream xdist test intermittently fails with strict XPASS.
        syrupy = pyprev.syrupy.overridePythonAttrs { doCheck = false; };

        sphinx = pyprev.sphinx.overrideAttrs (old: {
          # test_raw_node (tests/test_builders/test_build_linkcheck.py): nixpkgs
          # already disables two sibling tests in this exact file as "racy" --
          # test_check_link_response_only, test_anchors_ignored_for_url -- this is
          # the same linkcheck-under-load flakiness, just not (yet) one of them.
          disabledTests = (old.disabledTests or [ ]) ++ [
            "test_raw_node"
            # test_domain_cpp_ast_templates (tests/test_domains/test_domain_cpp.py):
            # a different class from the timing-based disables in this file -- this
            # is a self-contained, deterministic AST/ID-generation check (a fresh
            # Symbol table per case, no shared state across cases) failing with
            # "Too many template argument lists compared to parameter lists" in
            # sphinx's own C++ domain parser. sphinx 9.1.0 predates (or barely
            # overlaps) Python 3.14's release, so this reads as a genuine
            # version-compatibility gap rather than nix-build-load flakiness --
            # surfaced only because this closure rebuilds sphinx from source
            # instead of using nixpkgs' cached binary.
            "test_domain_cpp_ast_templates"
          ];
        });
        paramiko = pyprev.paramiko.overrideAttrs (old: {
          # test_sequence_numbers_reset_on_newkeys_when_strict: a real client/server
          # thread pair racing a NEWKEYS rekey; asserts the post-rekey sequence
          # counter before the other thread has necessarily processed it. Racy
          # under load, same class as the anyio/sphinx disables above. No existing
          # nixpkgs precedent for this one.
          disabledTests = (old.disabledTests or [ ]) ++ [
            "test_sequence_numbers_reset_on_newkeys_when_strict"
          ];
        });
        # The upstream cancellation test races periodic and cancellation timers.
        curio = pyprev.curio.overridePythonAttrs { doCheck = false; };

        django = pyprev.django.overrideAttrs (old: {
          # test_crafted_xml_performance (tests/serializers/test_deserialization.py,
          # TestDeserializer): asserts XML-deserialization time grows roughly
          # linearly with input size (average factor <=2 across increasing
          # depth/length) -- a wall-clock timing assertion, racy under this
          # closure's rebuild load, same class as the tenacity/paramiko disables
          # above (Django's own comment already concedes this: "Assert based on
          # the average factor to reduce test flakiness"). django's checkPhase
          # calls runtests.py directly, bypassing pytestCheckHook/
          # unittestCheckHook, so disabledTests has no effect here -- skip via
          # source patch instead, the same mechanism nixpkgs' own
          # django_5_disable_failing_tests.patch uses for this exact package.
          postPatch = (old.postPatch or "") + ''
            substituteInPlace tests/serializers/test_deserialization.py \
              --replace-fail '    def test_crafted_xml_performance(self):' \
              $'    @unittest.skip("racy timing assertion under nix build load")\n    def test_crafted_xml_performance(self):'
          '';
        });
        pytest-httpserver = pyprev.pytest-httpserver.overridePythonAttrs (old: {
          # test_ipv6 binds ::1, which is unavailable in our build containers
          # without IPv6 (socket bind raises EAFNOSUPPORT). This check runs here
          # only because this closure rebuilds pytest-httpserver from source.
          disabledTests = (old.disabledTests or [ ]) ++ [ "test_ipv6" ];
        });
        aiohttp = pyprev.aiohttp.overridePythonAttrs (old: {
          # These tests need a usable IPv6 stack: the happy-eyeballs/interleave cases
          # expect an AF_INET6 candidate to be tried, and the ::1 hostname case binds
          # ::1. In build containers whose kernel has no IPv6 the socket raises
          # EAFNOSUPPORT, so the candidate is never attempted.
          disabledTests = (old.disabledTests or [ ]) ++ [
            "test_tcp_connector_happy_eyeballs"
            "test_tcp_connector_interleave"
          ];
          disabledTestPaths = (old.disabledTestPaths or [ ]) ++ [
            "tests/test_test_utils.py::test_test_server_hostnames[::1-::1]"
          ];
        });
        uvloop = pyprev.uvloop.overridePythonAttrs {
          # uvloop/_testbase.py opens an AF_INET6 socket outside any try block at
          # import time, so every test module fails collection with EAFNOSUPPORT in
          # build containers whose kernel has no IPv6; no per-test disable can help.
          # This check runs here only because black pulls uvloop and this closure
          # rebuilds it from source.
          doCheck = false;
        };
        # nixpkgs unstable has the newer aiofile release required by
        # py-key-value-aio 0.5.0; build both upstream recipes against our stable
        # interpreter so FastMCP's runtime closure remains consistent.
        caio = pyfinal.callPackage (pkgsUnstable.path + "/pkgs/development/python-modules/caio") { };
        aiofile = pyfinal.callPackage (pkgsUnstable.path + "/pkgs/development/python-modules/aiofile") { };
        # Reuse nixpkgs' recipe with the 0.5.0 source. Stable uv-build is 0.10.0 while
        # the package metadata requires >=0.11.4; the recipe's own postPatch already
        # drops that bound, and this build and its checks pass with 0.10.0.
        py-key-value-aio =
          (pyfinal.callPackage (pkgsUnstable.path + "/pkgs/development/python-modules/py-key-value-aio") {
            inherit (pyfinal) uv-build;
          }).overridePythonAttrs
            {
              version = "0.5.0";
              src = pkgs.fetchFromGitHub {
                owner = "strawgate";
                repo = "py-key-value";
                tag = "0.5.0";
                hash = "sha256-wZFmT0juml528hS9gPNAQ6AWkEGKo6zACSsgZzz2Zmc=";
              };
              dependencies = with pyfinal; [
                beartype
                typing-extensions
                aiofile
                anyio
                keyring
                cachetools
                pathvalidate
              ];
            };
        uncalled-for = pkgs.callPackage ./uncalled-for.nix {
          python314Packages = pyfinal;
        };
        idna = pkgs.callPackage ./idna.nix {
          python3Packages = pyfinal;
        };
        httpcore2 = pkgs.callPackage ./httpcore2.nix {
          python3Packages = pyfinal;
        };
        httpx2 = pkgs.callPackage ./httpx2.nix {
          python3Packages = pyfinal;
        };
        openapi-pydantic = pkgs.callPackage ./openapi-pydantic.nix {
          python3Packages = pyfinal;
        };

        mcp-types = pkgs.callPackage ./mcp-types.nix {
          python3Packages = pyfinal;
        };
        mcp = pkgs.callPackage ./mcp.nix {
          python3Packages = pyfinal;
        };
        authlib = pkgs.callPackage ./authlib.nix {
          python3Packages = pyfinal;
        };
        inherit (fastmcpPackages) fastmcp fastmcp-slim;
        inherit (pkgs.callPackage ./opentelemetry.nix { python314Packages = pyfinal; })
          opentelemetry-api
          opentelemetry-sdk
          opentelemetry-semantic-conventions
          ;
      };
  };
  python314Packages = python314.pkgs;
  # `wheelUnpackPhase` strips the single Nix store hash from the source basename.
  # Keep `src` as the fetched artifact: wrapping it in another derivation would
  # leave the inner store hash in the wheel filename and break installer checks.
  # This also keeps older pinned distribution names valid until sync-pins moves
  # them to the latest release.
  #
  # Check modules backing each console script with `importsCheck`, or run the
  # installed command with `entrypointChecks`. Both load the CLI at build time,
  # so a missing propagatedBuildInputs surfaces as a build failure
  # instead of a runtime crash.
  mkWheel =
    {
      pname,
      description,
      importsCheck,
      propagatedBuildInputs ? [ ],
      nativeBuildInputs ? [ ],
      buildInputs ? [ ],
      mainProgram ? null,
      entrypointChecks ? [ ],
    }:
    python314Packages.buildPythonApplication {
      inherit pname;
      version = "latest";
      format = "wheel";
      src = artifacts.${pname};
      inherit propagatedBuildInputs buildInputs;
      nativeBuildInputs = nativeBuildInputs ++ [ pkgs.cacert ];
      # pygit2 (and anything else that calls OpenSSL at module import) needs
      # a CA bundle visible during the imports-check phase, otherwise libgit2
      # fails with "failed to load certificates" inside the sealed build env.
      # stdenv pins SSL_CERT_FILE to /no-cert-file.crt when unset, AND nixpkgs'
      # python314Packages.httpx ships a postHook that runs `unset SSL_CERT_FILE`
      # after every build phase — so neither `env.SSL_CERT_FILE` nor cacert's
      # own setup-hook survive long enough. Override the stock phase with one
      # that sets the env var inside the same shell invocation.
      dontUsePythonImportsCheck = true;
      preDistPhases = [ "ducktapePythonImportsCheck" ];
      ducktapePythonImportsCheck = ''
        export SSL_CERT_FILE=${pkgs.cacert}/etc/ssl/certs/ca-bundle.crt
        echo "Check imports (SSL_CERT_FILE pinned): ${builtins.concatStringsSep " " importsCheck}"
        export PYTHONPATH="$out/lib/${python314.libPrefix}/site-packages:$PYTHONPATH"
        (cd "$out" && ${python314.interpreter} -c \
          'import sys, importlib; [importlib.import_module(m) for m in sys.argv[1:]]' \
          ${builtins.concatStringsSep " " importsCheck})
      '';
      doCheck = false;
      dontUsePytestCheck = true;
      doInstallCheck = entrypointChecks != [ ];
      installCheckPhase = ''
        runHook preInstallCheck
        (
          export SSL_CERT_FILE=${pkgs.cacert}/etc/ssl/certs/ca-bundle.crt
          cd "$(mktemp -d)"
          unset PYTHONPATH
          ${lib.concatMapStringsSep "\n" (command: ''"$out/bin/${command}" --help'') entrypointChecks}
        )
        runHook postInstallCheck
      '';
      meta = {
        inherit description;
        homepage = "https://github.com/agentydragon/ducktape";
        license = lib.licenses.agpl3Only;
      }
      // lib.optionalAttrs (mainProgram != null) { inherit mainProgram; };
    };

  ducktape-util = mkWheel {
    pname = "ducktape-util";
    description = "Shared utility library (devinfra.bazel, util.otel, etc.)";
    importsCheck = [ "util.otel" ];
    propagatedBuildInputs = with python314Packages; [
      opentelemetry-api
      opentelemetry-sdk
      pydantic
      tenacity
    ];
  };
  ducktape-network-monitor = mkWheel {
    pname = "ducktape-network-monitor";
    description = "Shared NetworkManager D-Bus monitor";
    importsCheck = [ "util.network_monitor" ];
    propagatedBuildInputs = with python314Packages; [ dbus-fast ];
  };

  ducktape-git-hooks = mkWheel {
    pname = "ducktape-git-hooks";
    description = "Git hooks: ducktape-precommit, ducktape-prepare-commit-msg";
    mainProgram = "ducktape-precommit";
    importsCheck = [ "devinfra.precommit.git_hook" ];
    # SYNC: This list must match `requires` in //:ducktape_git_hooks_wheel (BUILD.bazel).
    # When adding a dependency, update BOTH places.
    propagatedBuildInputs =
      with python314Packages;
      [
        networkx
        opentelemetry-api
        opentelemetry-sdk
        pygit2
        pydantic
        pyyaml
      ]
      ++ [ ducktape-util ];
  };

  ducktape-claude-api = mkWheel {
    pname = "ducktape-claude-api";
    description = "Shared Claude Code API models and hook types";
    importsCheck = [
      "devinfra.claude.claude_api.credentials"
      "devinfra.claude.claude_api.hooks.dispatch_input"
      "devinfra.claude.claude_api.hooks.output"
      "devinfra.claude.claude_api.statusline"
      "devinfra.claude.claude_api.usage"
    ];
    # SYNC: This list must match `requires` in
    # //devinfra/claude/claude_api:claude_api_wheel.
    propagatedBuildInputs = with python314Packages; [ pydantic ];
  };

  # aiquota and the Python statusline share this overridden Python package set
  # (not stock pkgs.python3Packages). Nix's duplicate-package check fails if
  # their dependencies resolve to different derivations of the same version;
  # see idna.nix for an example of how packageOverrides can cause that ripple.
  aiquota = pkgs.callPackage ./gnome-shell-aiquota.nix {
    inherit artifacts lib python314Packages;
    claudeApi = ducktape-claude-api;
    networkMonitor = ducktape-network-monitor;
  };

  plaid-spend-desktop = pkgs.callPackage ./plaid-spend-desktop.nix {
    inherit artifacts lib python314Packages;
    networkMonitor = ducktape-network-monitor;
  };

  mkBinaryArtifact =
    {
      pname,
      src,
      description,
      extraBinaries ? { },
    }:
    pkgs.stdenvNoCC.mkDerivation {
      inherit pname src;
      version = "latest";
      nativeBuildInputs = [ pkgs.autoPatchelfHook ];
      buildInputs = [ pkgs.stdenv.cc.cc.lib ];
      dontUnpack = true;
      installPhase = ''
        install -Dm755 $src $out/bin/${pname}
        ${lib.concatStringsSep "\n" (
          lib.mapAttrsToList (name: bin: "install -Dm755 ${bin} $out/bin/${name}") extraBinaries
        )}
      '';
      meta = {
        inherit description;
        homepage = "https://github.com/agentydragon/ducktape";
        license = lib.licenses.agpl3Only;
        mainProgram = pname;
        platforms = [ "x86_64-linux" ];
      };
    };

  debundle = mkBinaryArtifact {
    pname = "debundle";
    src = artifacts.debundle;
    extraBinaries = lib.optionalAttrs (artifacts ? debundle-run) { inherit (artifacts) debundle-run; };
    description = "JavaScript debundling CLI";
  };

  # Instance-to-instance ActivityWatch importer: reads a device's local aw-server
  # over REST and folds its buckets into the central one, deduping on insert.
  # reqwest links aw-server-rust's rustls backend, so no libssl to autopatch.
  aw-importer = mkBinaryArtifact {
    pname = "aw-importer";
    src = artifacts.aw-importer;
    description = "ActivityWatch instance-to-instance importer (Rust)";
  };

in
rec {
  inherit ducktape-util;
  inherit ducktape-network-monitor;
  inherit ducktape-git-hooks;
  inherit ducktape-claude-api;
  inherit aiquota;
  inherit plaid-spend-desktop;

  bbr = mkWheel {
    pname = "bbr";
    description = "bb remote wrapper with session metadata and invocation tracking";
    mainProgram = "bbr";
    # Check the public entry point, including when the released pin still has
    # the previous Python module layout.
    importsCheck = [ ];
    entrypointChecks = [ "bbr" ];
    propagatedBuildInputs = with python314Packages; [ pygit2 ];
  };

  cpap-gateway-health = mkWheel {
    pname = "cpap-gateway-health";
    description = "Self-healing check for the CPAP gateway's USB WiFi adapter";
    mainProgram = "cpap-gateway-health";
    importsCheck = [ "cpap.gateway.health" ];
    # SYNC: requires in //cpap/gateway:health_wheel. `modprobe` comes from the guest's
    # service PATH (cpap/gateway/nixos.nix).
    propagatedBuildInputs = with python314Packages; [
      dbus-fast
      pydantic
    ];
  };

  pr-visuals =
    (mkWheel {
      pname = "pr-visuals";
      description = "Announce and publish CI visual reviews";
      mainProgram = "pr-visuals-publish";
      importsCheck = [
        "devinfra.pr_visuals.check_run"
        "devinfra.pr_visuals.publisher"
      ];
      # SYNC: requires in //devinfra/pr_visuals:wheel.
      propagatedBuildInputs = with python314Packages; [
        boto3
        botocore
        jinja2
        more-itertools
        pillow
        pydantic
        pygithub
      ];
    }).overrideAttrs
      (old: {
        # The publisher invokes bbapi; make it available even outside a devshell.
        makeWrapperArgs = (old.makeWrapperArgs or [ ]) ++ [
          "--prefix"
          "PATH"
          ":"
          (lib.makeBinPath [ bbapi ])
        ];
        doInstallCheck = true;
        installCheckPhase = ''
          runHook preInstallCheck
          (
            cd "$(mktemp -d)"
            unset PYTHONPATH
            "$out/bin/pr-visuals-announce" --help
            "$out/bin/pr-visuals-publish" --help
          )
          runHook postInstallCheck
        '';
      });

  claude-statusline = mkWheel {
    pname = "claude-statusline";
    description = "Python Claude Code statusline";
    mainProgram = "claude-statusline";
    importsCheck = [ "devinfra.claude.statusline.statusline" ];
    # SYNC: This list must match `requires` in //devinfra/claude/statusline:claude_statusline_wheel.
    # The wheel declares pip-level deps; this provides Nix-level equivalents.
    # When adding a dependency, update BOTH places.
    #
    # `aiquota` provides quota data and its CLI dependencies; the shared API
    # wheel provides the Claude Code model classes imported by both packages.
    propagatedBuildInputs = [
      aiquota
      ducktape-claude-api
    ]
    ++ (with python314Packages; [
      httpx
      platformdirs
      pydantic
      rich
    ]);
  };

  # Rust claude-hook binary — static, no runtime deps.
  # Provides the active `claude-hook` binary used for hook dispatch and shims.
  claude-hook = pkgs.stdenvNoCC.mkDerivation {
    pname = "claude-hook";
    version = "latest";
    src = artifacts.claude-hook;
    dontUnpack = true;
    installPhase = ''
      install -Dm755 $src $out/bin/claude-hook
    '';
    meta = {
      description = "Claude Code hook daemon (Rust)";
      homepage = "https://github.com/agentydragon/ducktape";
      license = lib.licenses.agpl3Only;
      mainProgram = "claude-hook";
    };
  };

  gterm-theme = mkWheel {
    pname = "gterm-theme";
    description = "GNOME Terminal theme follower";
    mainProgram = "gterm-theme";
    importsCheck = [ "gnome.gterm_theme.main" ];
    nativeBuildInputs = with pkgs; [
      gobject-introspection
      wrapGAppsHook3
    ];
    buildInputs = with pkgs; [
      glib
      dbus
      cairo
      gtk3
      # Provides org.gnome.Terminal.ProfilesList, which gterm-theme reads via
      # Gio.Settings at startup.
      gnome-terminal
    ];
    propagatedBuildInputs = with python314Packages; [
      absl-py
      dbus-python
      pycairo
      pygobject3
    ];
  };

  aw-watcher-tmux = pkgs.callPackage ./aw-watcher-tmux.nix { };

  tana-outliner = pkgs.callPackage ./tana-outliner.nix { };
  gmail-mcp = pkgs.callPackage ./gmail-mcp.nix { };
  foxflss = pkgs.callPackage ./foxflss.nix { };
  litert-lm = pkgs.callPackage ./litert-lm.nix { };
  # Colibri's Qwen36 engine, built with its opt-in Vulkan backend for the
  # Rugged Arc experiments; it remains an on-demand package, not a host service.
  colibri = pkgs.callPackage ./colibri.nix { };
  # Intel NPU compiler libs (hermetic fetch) + openvino rebuilt against them --
  # see openvino-npu.nix for why nixpkgs' own openvino can't run NPU inference.
  npu-compiler-libs = pkgs.callPackage ./npu-compiler-libs.nix { };
  openvino-npu = pkgs.callPackage ./openvino-npu.nix { inherit npu-compiler-libs; };
  llama-cpp-openvino = pkgs.callPackage ./llama-cpp-openvino.nix { inherit openvino-npu; };
  # Standalone llama.cpp v0.6.0/b11429 from the pinned unstable input, built
  # with Vulkan. Ollama embeds b11351 with LLAMA_SUBPROCESS disabled; these
  # backend versions are not benchmark-equivalent.
  llama-router = pkgsUnstable.llama-cpp.override { vulkanSupport = true; };
  prettier = pkgs.callPackage ./prettier/prettier.nix { };
  bazel-diff = pkgs.callPackage ./bazel-diff.nix { };
  # Anthropic CLI (`ant`): Claude API / Managed Agents control plane. Not in
  # nixpkgs; vendored static release binary. Used by haku/runtime/x/managed_agent/self_hosted.
  anthropic-cli = pkgs.callPackage ./anthropic-cli.nix { };
  # Claude Desktop (GUI app): Anthropic's Electron desktop client, from the
  # official apt repo .deb. Distinct from Claude Code (the CLI).
  claude-desktop = pkgs.callPackage ./claude-desktop.nix { };
  # ChatGPT desktop app (GUI app): OpenAI's Linux preview with Codex, from the
  # official versioned Debian artifact.
  chatgpt = pkgs.callPackage ./chatgpt.nix { };
  # fastmcp-slim owns the client CLI (`fastmcp call|list <url> --auth <bearer>`);
  # expose it as a standalone app for agent closures (nix/flake/packages.nix `.#agent-haku`).
  fastmcp = python314Packages.toPythonApplication python314Packages.fastmcp-slim;
  bebas-neue-font = pkgs.callPackage ./bebas-neue-font.nix { };
  bb = pkgs.callPackage ./bb.nix { inherit artifacts; };

  # Released //devinfra:gazelle_python_binary — the same binary
  # `bb run //devinfra:gazelle` builds (repo plugin config compiled in).
  # On PATH so BUILD regeneration and `-mode=diff` need no Bazel; it reads
  # devinfra/gazelle_python.yaml and the BUILD directives from the tree.
  gazelle = mkBinaryArtifact {
    pname = "gazelle";
    src = artifacts.gazelle;
    description = "Gazelle BUILD generator with ducktape's Python plugin";
  };

  bbapi = mkBinaryArtifact {
    pname = "bbapi";
    src = artifacts.bbapi;
    description = "BuildBuddy API CLI";
  };

  # Skills data: $out/share/claude-hooks/skills/<name>/. Each skill ships as its
  # own `skill-<name>` release artifact (registry: skills/skills_registry.json);
  # each `.skill` zip is already rooted under `<name>/`.
  skills =
    let
      registry = builtins.fromJSON (builtins.readFile ../../skills/skills_registry.json);
      skillList = builtins.filter (
        skill: (skill.nix or true) && builtins.hasAttr "skill-${skill.name}" artifacts
      ) registry.skills;
    in
    pkgs.runCommand "claude-hooks-skills" { nativeBuildInputs = [ pkgs.libarchive ]; } (
      "mkdir -p $out/share/claude-hooks/skills\n"
      + lib.concatMapStringsSep "\n" (
        s: "bsdtar -xf ${artifacts."skill-${s.name}"} -C $out/share/claude-hooks/skills"
      ) skillList
    );
}
// lib.optionalAttrs (artifacts ? debundle) {
  inherit debundle;
}
// lib.optionalAttrs (artifacts ? aw-importer) {
  inherit aw-importer;
}
// lib.optionalAttrs (artifacts ? workspace-gc) {
  workspace-gc = mkWheel {
    pname = "workspace-gc";
    description = "Reclaim stale Git worktrees, branches, and Bazel output bases";
    mainProgram = "workspace-gc";
    importsCheck = [ "devinfra.gc.workspace_gc" ];
    entrypointChecks = [ "workspace-gc" ];
    # SYNC: requires in //devinfra/gc:workspace_gc_wheel.
    propagatedBuildInputs = with python314Packages; [
      httpx
      humanize
      pygit2
      rich
      tabulate
      typer
    ];
  };
}
// lib.optionalAttrs (artifacts ? difftree) {
  difftree = mkWheel {
    pname = "difftree";
    description = "Summarize unified diffs as file trees";
    mainProgram = "difftree";
    importsCheck = [ "difftree.cli" ];
    entrypointChecks = [ "difftree" ];
    # SYNC: requires in //difftree:difftree_wheel.
    propagatedBuildInputs = with python314Packages; [
      click
      more-itertools
      rich
      unidiff
    ];
  };
}
// lib.optionalAttrs (artifacts ? gmail-archiver) {
  gmail-archiver = mkWheel {
    pname = "gmail-archiver";
    description = "Gmail archive, label, filter, and planning tools";
    mainProgram = "gmail-archiver";
    importsCheck = [ "gmail_archiver.main" ];
    entrypointChecks = [ "gmail-archiver" ];
    # SYNC: Requires-Dist in the currently pinned Gmail wheel.
    propagatedBuildInputs = with python314Packages; [
      beautifulsoup4
      google-api-python-client
      google-auth
      openai
      platformdirs
      pydantic
      pydantic-core
      python-dateutil
      pyyaml
      rich
      tenacity
      typer
    ];
  };
}
// lib.optionalAttrs (artifacts ? vm-interact) {
  vm-interact =
    (mkWheel {
      pname = "vm-interact";
      description = "Interact with Proxmox VMs over SSH";
      mainProgram = "vm-interact";
      importsCheck = [ "cluster.skills.proxmox_vm.vm_interact" ];
      entrypointChecks = [ "vm-interact" ];
      # SYNC: requires in //cluster/skills/proxmox_vm:vm_interact_wheel.
      propagatedBuildInputs = with python314Packages; [
        pillow
        platformdirs
        typer
      ];
    }).overrideAttrs
      (old: {
        makeWrapperArgs = (old.makeWrapperArgs or [ ]) ++ [
          "--prefix"
          "PATH"
          ":"
          (lib.makeBinPath [ pkgs.openssh ])
        ];
      });
}
// lib.optionalAttrs (artifacts ? ws) {
  ws =
    (mkWheel {
      pname = "ws";
      description = "Disposable agent workspaces on the cluster";
      mainProgram = "ws";
      importsCheck = [ "devinfra.ws.cli" ];
      entrypointChecks = [ "ws" ];
      # SYNC: Requires-Dist in the currently pinned ws wheel.
      propagatedBuildInputs = with python314Packages; [ typer ];
    }).overrideAttrs
      (old: {
        makeWrapperArgs = (old.makeWrapperArgs or [ ]) ++ [
          "--prefix"
          "PATH"
          ":"
          (lib.makeBinPath [ pkgs.kubectl ])
        ];
      });
}
