{
  lib,
  stdenvNoCC,
  fetchFromGitHub,
  makeWrapper,
  bash,
  coreutils,
  curl,
  gawk,
  tmux,
}:

stdenvNoCC.mkDerivation {
  pname = "aw-watcher-tmux";
  version = "unstable";

  src = fetchFromGitHub {
    owner = "akohlbecker";
    repo = "aw-watcher-tmux";
    rev = "efaa7610add52bd2b39cd98d0e8e082b1e126487";
    hash = "sha256-L6YLyEOmb+vdz6bJdB0m5gONPpBp2fV3i9PiLSNrZNM=";
  };

  nativeBuildInputs = [ makeWrapper ];

  installPhase = ''
    runHook preInstall

    install -Dm755 scripts/monitor-session-activity.sh $out/bin/aw-watcher-tmux
    patchShebangs $out/bin/aw-watcher-tmux
    # The upstream plugin logs every heartbeat payload and its temporary filename.
    # Keep the systemd journal useful while preserving actual error output.
    # Remove this downstream privacy/noise filter if upstream stops logging these
    # fields or adds a supported quiet mode.
    sed -i '/^echo \$TMP_FILE$/d; /^    echo "\$PAYLOAD"$/d' $out/bin/aw-watcher-tmux
    # Without a tmux server both tmux calls print "no server running" / "error connecting to
    # <socket>" to stderr, which is the journal: every 10 s poll plus once per option at startup.
    # The script's own exit-status check never sees tmux's failure (it tests awk, the pipeline's
    # last command), so nothing consumes that output. Drop this if upstream gains a quiet mode.
    substituteInPlace $out/bin/aw-watcher-tmux \
      --replace-fail 'tmux show-option -gqv "$1"' 'tmux show-option -gqv "$1" 2>/dev/null' \
      --replace-fail 'tmux list-sessions |' 'tmux list-sessions 2>/dev/null |'
    wrapProgram $out/bin/aw-watcher-tmux \
      --prefix PATH : ${
        lib.makeBinPath [
          bash
          coreutils
          curl
          gawk
          tmux
        ]
      }

    runHook postInstall
  '';

  meta = {
    description = "ActivityWatch watcher for tmux session and pane activity";
    homepage = "https://github.com/akohlbecker/aw-watcher-tmux";
    license = lib.licenses.mit;
    mainProgram = "aw-watcher-tmux";
    platforms = lib.platforms.unix;
  };
}
