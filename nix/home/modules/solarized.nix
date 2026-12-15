# Solarized theming configuration
# GNOME Terminal themes, bat, delta, MC, and automatic light/dark switching
{
  pkgs,
  lib,
  enableGui,
  solarizedLight,
  solarizedDark,
  terminalFont,
  ...
}:
let
  autoProfile = "50b88bb4-6263-4bbb-9b2d-11d6a8463e58";
  lightProfile = "b1dcc9dd-5262-4d8d-a863-c897e6d979b9";
  darkProfile = "5083e06b-024e-46be-9cd2-892b814f1fc8";

  # Theme switching scripts - wrappers around gterm-theme.
  # Installed to PATH via home.packages; called by Night Theme Switcher
  # extension on sunrise/sunset and available for manual use.
  # TODO: Find a way to update running Codex CLI sessions on day/night changes.
  # Codex 0.167.0 caches the terminal colors at startup, so its adaptive syntax
  # theme and contrast-dependent UI can become unreadable after a switch.
  mkThemeCommand =
    name: profile:
    pkgs.writeShellApplication {
      inherit name;
      text = "gterm-theme --target_profile=${autoProfile} --profile=${profile}";
    };
  setLight = mkThemeCommand "set_light_theme" lightProfile;
  setDark = mkThemeCommand "set_dark_theme" darkProfile;

  batTheme = "Solarized (dark)";
in
{
  home.packages = [
    pkgs.gobject-introspection
    pkgs.glib
    setLight
    setDark
  ];

  # Bat theme environment variables for light/dark mode switching
  home.sessionVariables = {
    BAT_THEME_DARK = batTheme;
    BAT_THEME_LIGHT = "Solarized (light)";
    # Default to dark theme
    BAT_THEME = batTheme;

    # Midnight Commander skin
    MC_SKIN = "$HOME/.config/mc/solarized.ini";
  };

  # Midnight Commander Solarized skin
  xdg.configFile."mc/solarized.ini".source = (pkgs.formats.ini { }).generate "mc-solarized.ini" {
    skin.description = "Solarized";
    Lines = {
      lefttop = "┌";
      righttop = "┐";
      centertop = "─";
      centerbottom = "─";
      leftbottom = "└";
      rightbottom = "┘";
      leftmiddle = "├";
      rightmiddle = "┤";
      centermiddle = "┼";
      horiz = "─";
      vert = "│";
      thinhoriz = "─";
      thinvert = "│";
    };
    core = {
      _default_ = "lightgray;black";
      selected = "white;blue";
      marked = "white";
      markselect = "brightred;blue";
      gauge = ";yellow";
      input = "black;brown";
      reverse = "blue;green";
    };
    dialog = {
      _default_ = "black;lightgray";
      dfocus = "black;green";
      dhotnormal = "blue;lightgray";
      dhotfocus = "blue;green";
    };
    error = {
      _default_ = "white;red";
      errdhotnormal = "brightgreen;";
      errdhotfocus = "blue;green";
    };
    filehighlight = {
      directory = "cyan;";
      executable = "brightred;";
      symlink = "magenta;";
      stalelink = "lightgray;red";
      device = "brown;blue";
      special = "black;blue";
      core = "brightcyan;";
      temp = "brightgreen;";
      archive = "brightmagenta;";
      doc = "red;";
      source = "green;";
      media = "brown;";
      graph = "blue;";
      database = ";";
    };
    menu = {
      _default_ = "black;lightgray";
      menuhot = "brightred;";
      menusel = "blue;green";
      menuhotsel = "brightmagenta;green";
      menuinactive = "lightgray;black";
    };
    help = {
      _default_ = "lightgray;blue";
      helpitalic = "gray;";
      helpbold = "white;";
      helplink = "brown;";
      helpslink = "brightmagenta;green";
    };
    editor = {
      _default_ = "lightgray;black";
      editbold = "green;blue";
      editmarked = "lightgray;green";
      editwhitespace = "brightblue;blue";
      editlinestate = "brightmagenta";
      bookmark = "white;red";
      bookmarkfound = "black;green";
    };
    viewer.viewunderline = "brighmagenta;black";
    buttonbar = {
      hotkey = "lightgray;black";
      button = "white;blue";
    };
    widget-common = {
      sort-sign-up = "↓";
      sort-sign-down = "↑";
    };
    widget-panel = {
      hiddenfiles-sign-show = "⋅";
      hiddenfiles-sign-hide = "•";
      history-prev-item-sign = "«";
      history-next-item-sign = "»";
      history-show-list-sign = "^";
    };
  };

  # GNOME Terminal Solarized profiles using nix-colors schemes (GUI only)
  # The switcher copies colors from these source profiles into Auto.
  programs.gnome-terminal = lib.mkIf enableGui {
    enable = true;
    showMenubar = false;

    profile =
      let
        mkProfile = visibleName: p: bold: {
          inherit visibleName;
          scrollOnOutput = false;
          font = "${terminalFont.family} ${toString terminalFont.size}";
          colors = {
            foregroundColor = "#${p.base05}";
            backgroundColor = "#${p.base00}";
            boldColor = "#${bold}";
            cursor = {
              foreground = "#${p.base00}";
              background = "#${p.base05}";
            };
            palette = map (hex: "#${hex}") [
              p.base01 # black
              p.base08 # red
              p.base0B # green
              p.base09 # yellow/orange
              p.base0D # blue
              p.base0E # magenta
              p.base0C # cyan
              p.base06 # white
              p.base00 # bright black
              p.base08 # bright red
              p.base0B # bright green
              p.base0A # bright yellow
              p.base0D # bright blue
              p.base0F # bright magenta (violet)
              p.base0C # bright cyan
              p.base07 # bright white
            ];
          };
        };
        light = solarizedLight.palette;
        dark = solarizedDark.palette;
      in
      {
        ${lightProfile} = mkProfile "Solarized Light" light light.base04 // {
          default = true;
        };
        ${darkProfile} = mkProfile "Solarized Dark" dark dark.base06;
      };
  };

  # Bat configuration with Solarized themes
  programs.bat = {
    enable = true;
    config = {
      # Default theme - can be overridden by BAT_THEME environment variable
      theme = batTheme;
    };
  };

  # Delta - better git diffs with Solarized theme
  programs.delta = {
    enable = true;
    enableGitIntegration = true;
    options = {
      navigate = true;
      light = false; # Default to dark theme
      side-by-side = true;
      line-numbers = true;
      syntax-theme = batTheme; # Use same theme as bat
      features = "decorations";
      decorations = {
        commit-decoration-style = "bold yellow box ul";
        file-style = "bold yellow ul";
        file-decoration-style = "none";
        hunk-header-decoration-style = "cyan box ul";
      };
      line-numbers-left-style = "cyan";
      line-numbers-right-style = "cyan";
      line-numbers-minus-style = "124";
      line-numbers-plus-style = "28";
    };
  };

  # Night Theme Switcher extension — package and enabled-extensions via programs.gnome-shell
  programs.gnome-shell.extensions = lib.mkIf enableGui [
    { package = pkgs.gnomeExtensions.night-theme-switcher; }
  ];

  dconf.settings = lib.mkIf enableGui {
    # Home Manager owns membership and identity; gterm-theme owns Auto's colors.
    "org/gnome/terminal/legacy/profiles:" = {
      default = lib.mkForce autoProfile;
      list = lib.mkForce [
        darkProfile
        lightProfile
        autoProfile
      ];
    };
    "org/gnome/terminal/legacy/profiles:/:${autoProfile}".visible-name = "Auto";

    # Set default terminal
    "org/gnome/desktop/applications/terminal" = {
      exec = "gnome-terminal.wrapper";
      exec-arg = lib.hm.gvariant.mkNothing lib.hm.gvariant.type.string; # Unset the argument
    };

    # Night Theme Switcher extension settings
    "org/gnome/shell/extensions/nightthemeswitcher/commands" = {
      enabled = true;
      sunrise = setLight.name;
      sunset = setDark.name;
    };
  };
}
