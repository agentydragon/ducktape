// The Vite config every `vite_bundle` uses (<vite_bundle.bzl>). Vite runs in the app's package.

import { readFile } from "node:fs/promises";
import tailwindcss from "@tailwindcss/vite";

const HASHED = "chunks/[name]-[hash]";
const HASH_ENTRY = Boolean(process.env.VITE_BUNDLE_HASH_ENTRY);

/** ts_library writes a `.js.map` beside each module; without this, stack traces stop at tsc's output. */
const compiledSourceMaps = {
  name: "compiled-source-maps",
  load: {
    filter: { id: { include: /^[^\0].*\.js$/, exclude: /node_modules/ } }, // `\0` marks virtual modules
    async handler(id) {
      const [code, map] = await Promise.all([readFile(id, "utf8"), readFile(`${id}.map`, "utf8").catch(missing)]);
      return { code, map };
    },
  },
};

/** A hand-written `.js` module has no map. */
function missing(error) {
  if (error.code !== "ENOENT") throw error;
  return null;
}

/**
 * Browsers keep a hashed chunk forever, and its hash does not cover what it imports from `main.js`,
 * whose name is fixed. After a deploy, such a chunk could run against another build's exports.
 */
const chunksNeverImportEntry = {
  name: "chunks-never-import-entry",
  generateBundle(_options, bundle) {
    for (const file of Object.values(bundle)) {
      if (file.type === "chunk" && file.imports.includes("main.js")) {
        this.error(`${file.fileName} imports main.js, which changes without changing the chunk's name`);
      }
    }
  },
};

export default {
  plugins: [tailwindcss(), compiledSourceMaps, chunksNeverImportEntry],
  build: {
    target: "es2022",
    sourcemap: true,
    rolldownOptions: {
      input: { main: "index.html" },
      // By default Rolldown keeps modules shared with on-demand chunks in main.js; see chunksNeverImportEntry.
      experimental: { chunkOptimization: false },
      output: {
        entryFileNames: HASH_ENTRY ? `${HASHED}.js` : "main.js",
        chunkFileNames: `${HASHED}.js`,
        assetFileNames: ({ names }) => (!HASH_ENTRY && names.includes("main.css") ? "main.css" : `${HASHED}[extname]`),
        codeSplitting: {
          // Libraries the first load needs, apart from app code so that they stay cached across deploys.
          // Without `$initial` this would pull on-demand libraries into the first load.
          groups: [{ name: "vendor", test: /node_modules/, tags: ["$initial"] }],
        },
      },
    },
  },
};
