// The Vite config every `vite_script` uses. <vite_script.bzl> sets these variables.

import tailwindcss from "@tailwindcss/vite";

const { NODE_ENV, VITE_SCRIPT_ENTRY, VITE_SCRIPT_JS, VITE_SCRIPT_CSS } = process.env;

/** Bazel drops a file that the target does not declare, without a message. */
const declaredOutputsOnly = {
  name: "declared-outputs-only",
  generateBundle(_options, bundle) {
    for (const file of Object.keys(bundle)) {
      if (file !== VITE_SCRIPT_JS && file !== VITE_SCRIPT_CSS) {
        this.error(`${file} is not a declared output; a script that imports CSS needs out_css`);
      }
    }
  },
};

export default {
  plugins: [tailwindcss(), declaredOutputsOnly],
  publicDir: false,
  build: {
    target: "es2022",
    minify: NODE_ENV === "production",
    // The output directory can also hold inputs.
    emptyOutDir: false,
    cssCodeSplit: false,
    // Images and fonts become data URLs, since there is no second file to load them from.
    assetsInlineLimit: () => true,
    modulePreload: false,
    rolldownOptions: {
      input: VITE_SCRIPT_ENTRY,
      output: {
        format: "iife",
        codeSplitting: false,
        entryFileNames: VITE_SCRIPT_JS,
        assetFileNames: VITE_SCRIPT_CSS ?? "[name][extname]",
      },
    },
  },
};
