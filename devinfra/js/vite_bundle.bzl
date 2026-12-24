"""Macro for bundling a browser SPA with Vite, using the one config in <vite_bundle.config.mjs>.

This needs remote execution, the repository's default, where an undeclared import fails the build.
**Gotcha:** a local sandbox holds symlinks to the inputs. Vite follows them out, so it can read
undeclared files, and then fails because `index.html` lies outside its root.
"""

load("@npm_ducktape//:vite/package_json.bzl", vite_bin = "bin")

def vite_bundle(name, srcs, base = "/", hash_entry = False, visibility = None):
    """Bundle the calling package's `index.html` and what it loads into a served `dist` directory.

    `main.js` and `main.css` keep those names, so browsers must revalidate them along with
    `index.html`. A server must do that by content: Bazel normalizes mtimes, and a rebuild that
    changes only the chunk names in these files keeps their size. In Python, use
    `//util:vite_bundle_files`. Every other script and stylesheet is content-hashed under `chunks/`
    and can be cached forever. Library code from the first load gets its own chunk, so editing app
    code leaves it cached. Vite adds the stylesheet and preload links to the page itself.

    Files the page itself links to, such as its icon, are hashed too unless they are in `public/`.

    CSS that imports `tailwindcss` gets the utilities for the class names found in this package's
    inputs. Name any other directory with `@source`.

    Args:
        name: Target name.
        srcs: `index.html`, which loads the entry module from the package root, such as `/main.js`;
            the library with that module; and files under `public/`, copied to the root of `dist` as
            they are.
        base: Path the server mounts `dist` at, starting and ending in `/`, or `./` when the page
            finds its files relative to itself. Vite puts it before the URLs it writes; `index.html`
            names its entry and `public/` files from `/` without it.
        hash_entry: Hash `main.js` and `main.css` under `chunks/` too, leaving only `index.html` to
            revalidate. For a server that sends the page `no-store` and has no content ETags.
            During a rollout, a page from one build can then name an entry that a replica still on
            another build does not have; fixed names avoid that.
        visibility: Visibility of the directory target.
    """
    vite_bin.vite(
        name = name,
        srcs = srcs + [Label("//devinfra/js:vite_bundle_config")],
        args = [
            "build",
            "--config",
            "../" * len(native.package_name().split("/")) + "devinfra/js/vite_bundle.config.mjs",
            # The default bundles the config and writes the result beside it.
            "--configLoader",
            "native",
            "--base",
            base,
        ],
        chdir = native.package_name(),
        env = {"VITE_BUNDLE_HASH_ENTRY": "1"} if hash_entry else {},
        out_dirs = ["dist"],
        visibility = visibility,
    )
