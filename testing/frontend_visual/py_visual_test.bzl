"""Bazel wiring for package-owned Python visual tests."""

load("//devinfra/python:defs.bzl", "py_test")

def py_visual_test(
        name,
        harness,
        title,
        test_module,
        assets = [],
        fonts = None,
        font_family = None,
        stylesheets = [],
        page_url = None,
        served_documents = {},
        test_srcs = [],
        test_deps = [],
        env = {},
        tags = [],
        args = [],
        **kwargs):
    """Run Python tests with hermetic browser assets and visual-review metadata.

    `test_module` is a pytest_bazel entry point. Harness assets are runfiles, not an
    instruction table; the test owns selection, actions, assertions and capture.
    `page_url` serves the bundle and `stylesheets` from that address as one in-memory
    document; without it the page is the `index.html` beside the bundle.
    `served_documents` supplies mocked iframe documents.
    """
    if fonts != None and font_family == None:
        fail("py_visual_test(%s) brings its own fonts, so it must name the font_family they force; " % name +
             "left unset, the render assertion cannot verify the app-owned font.")
    if fonts == None and font_family != None:
        fail("py_visual_test(%s) names font_family but does not provide the app-owned fonts; " % name +
             "pass both together.")
    if stylesheets and page_url == None:
        fail("py_visual_test(%s) sets stylesheets, which only a page_url document uses." % name)

    visual_env = dict(env)
    visual_env["HARNESS_PATH"] = "$(rlocationpath %s)" % harness
    visual_env["VISUAL_TITLE"] = title
    if font_family:
        visual_env["EXPECTED_FONT_FAMILY"] = font_family
    if page_url != None:
        visual_env["PAGE_URL"] = page_url
        visual_env["STYLESHEET_PATHS"] = " ".join(["$(rlocationpath %s)" % sheet for sheet in stylesheets])

    if served_documents:
        visual_env["SERVED_DOCUMENTS"] = json.encode(
            {url: "$(rlocationpath %s)" % document for url, document in served_documents.items()},
        )

    py_test(
        name = name,
        main_module = test_module,
        srcs = test_srcs,
        data = assets + stylesheets + served_documents.values() + [harness] +
               ([fonts] if fonts != None else []),
        env = visual_env,
        tags = tags + ["visual"],
        args = ["-p", "testing.frontend_visual.fixtures"] + args,
        deps = [
            "//:conftest",
            "//testing/frontend_visual:fixtures",
        ] + test_deps,
        **kwargs
    )
