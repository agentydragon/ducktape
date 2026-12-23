// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { CHUNK_LOAD_FAILED } from "./chunk_load";
import { isRegisteredLanguage } from "./code_block";
import type * as Editor from "./code_block_editor";
import type * as Languages from "./code_block_languages";
import { deferred } from "./testing/deferred";
import { cleanupMounted, renderWithMantine } from "./testing/react";

afterEach(async () => {
  await cleanupMounted();
  vi.doUnmock("./code_block_editor");
  vi.doUnmock("./code_block_languages");
  vi.restoreAllMocks();
});

describe("CodeBlock language support", () => {
  it("distinguishes a registered language from an unknown one", () => {
    expect(isRegisteredLanguage("typescript")).toBe(true);
    expect(isRegisteredLanguage("unknown")).toBe(false);
  });
});

// The suite's setup loads CodeMirror before every spec. These cases take a fresh copy of the code
// views whose CodeMirror chunk they hold back.
describe("code views before CodeMirror arrives", () => {
  it("shows a block's text plain, hidden characters marked, until its editor arrives", async () => {
    const editor = deferred<typeof Editor>();
    vi.resetModules();
    vi.doMock("./code_block_editor", () => editor.promise);
    const fresh = await import("./code_block");

    const container = await renderWithMantine(<fresh.CodeBlock text={"echo test-\u202eoutput"} language="bash" />);
    expect(container.querySelector("pre.ui-code-text")?.textContent).toBe("echo test-⟦RLO⟧output");
    expect(container.querySelector(".cm-editor")).toBeNull();

    editor.resolve(await vi.importActual<typeof Editor>("./code_block_editor"));
    await act(() => fresh.CODE_BLOCK_EDITOR.load());
    expect(container.querySelector(".cm-editor .cm-content")?.textContent).toContain("echo test-");
    expect(container.querySelector("pre.ui-code-text")).toBeNull();
  });

  it("keeps the plain text and reports the failed chunk when the editor cannot load", async () => {
    const editor = deferred<typeof Editor>();
    vi.resetModules();
    vi.doMock("./code_block_editor", () => editor.promise);
    const fresh = await import("./code_block");
    vi.spyOn(console, "warn").mockImplementation(() => {});
    const failed = vi.fn();
    window.addEventListener(CHUNK_LOAD_FAILED, failed);

    const container = await renderWithMantine(<fresh.CodeBlock text="echo test-output" />);
    editor.reject(new Error("test chunk missing"));
    await vi.waitFor(() => expect(failed).toHaveBeenCalledOnce());
    window.removeEventListener(CHUNK_LOAD_FAILED, failed);

    expect(container.querySelector("pre.ui-code-text")?.textContent).toBe("echo test-output");
    expect(container.querySelector(".cm-editor")).toBeNull();
  });

  it("shows inline code uncoloured until its grammar arrives", async () => {
    const languages = deferred<typeof Languages>();
    vi.resetModules();
    vi.doMock("./code_block_languages", () => languages.promise);
    const fresh = await import("./code_block");

    const container = await renderWithMantine(<fresh.InlineCode text='echo "test-output"' language="bash" />);
    expect(container.querySelector("code")?.textContent).toBe('echo "test-output"');
    expect(container.querySelector(".ui-tok-string")).toBeNull();

    languages.resolve(await vi.importActual<typeof Languages>("./code_block_languages"));
    await act(() => fresh.CODE_BLOCK_LANGUAGES.load());
    expect(container.querySelector(".ui-tok-string")?.textContent).toBe('"test-output"');
  });
});
