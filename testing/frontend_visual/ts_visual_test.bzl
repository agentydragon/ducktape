"""Run package-owned Vitest suites with the shared Chromium visual harness."""

def ts_visual_test(name, test_rule, srcs, harness, title, assets = [], deps = [], shard_count = 1, tags = []):
    """Supply an HTML entry point and its bundles to a configured vitest_test_for rule."""
    test_rule(
        name = name,
        srcs = srcs,
        copy_data_to_bin = False,
        data = [harness] + assets + [
            "//testing/frontend_visual:browser_assets",
            "@chrome_headless_shell//:executable",
        ],
        env = {
            "CHROME": "$(rlocationpath @chrome_headless_shell//:executable)",
            "HARNESS_PATH": "$(rlocationpath %s)" % harness,
            "VISUAL_TITLE": title,
        },
        tags = ["visual"] + tags,
        shard_count = shard_count if shard_count > 1 else None,
        deps = deps + [
            "//testing/frontend_visual:visual_page",
            "//:node_modules/playwright",
            "//:node_modules/vitest",
        ],
    )
