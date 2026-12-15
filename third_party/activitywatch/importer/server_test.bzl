"""Importer tests that run against two real aw-servers."""

load("@rules_rust//rust:defs.bzl", "rust_test")

def aw_server_test(name, src):
    """A `rust_test` that spins up a source and a destination aw-server and imports between them over HTTP.

    rlocationpath resolves the server binary from the test's runfiles; single-threaded
    so the one-time XDG/HOME setup for the in-process AwClient can't race.

    Args:
      name: target name.
      src: the test's Rust source, also its crate root.
    """
    rust_test(
        name = name,
        size = "small",
        srcs = [src],
        crate_root = src,
        data = ["@aw_server_rust//:aw_server_bin"],
        edition = "2024",
        env = {
            "AW_SERVER_BIN": "$(rlocationpath @aw_server_rust//:aw_server_bin)",
            "RUST_TEST_THREADS": "1",
        },
        deps = [
            ":aw_importer",
            "//importer/testing:servers",
            "@aw_server_crates//:chrono",
            "@aw_server_crates//:serde_json",
            "@aw_server_rust//:aw_models",
        ],
    )
