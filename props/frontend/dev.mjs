#!/usr/bin/env node
// Development server: Vite, which proxies API requests to the backend that this also starts.

import { spawn } from "child_process";
import { existsSync, mkdtempSync, realpathSync } from "fs";
import { tmpdir } from "os";
import { delimiter, dirname, join, relative, resolve } from "path";
import { fileURLToPath } from "url";
import { createServer } from "vite";

const root = dirname(fileURLToPath(import.meta.url));

const FRONTEND_PORT = 5173;
const BACKEND_PORT = 8000;
const HOST = "localhost";

// Parse command line args
const args = process.argv.slice(2);
const skipBackend = args.includes("--frontend-only");

// Color codes for log prefixes
const C = {
  reset: "\x1b[0m",
  cyan: "\x1b[36m",
  yellow: "\x1b[33m",
  green: "\x1b[32m",
  dim: "\x1b[2m",
};

function prefixLines(prefix, color, data) {
  const lines = data
    .toString()
    .split("\n")
    .filter((l) => l.trim());
  for (const line of lines) {
    console.log(`${color}[${prefix}]${C.reset} ${line}`);
  }
}

// Health check with polling
async function waitForBackend(timeoutMs = 30000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try {
      const res = await fetch(`http://127.0.0.1:${BACKEND_PORT}/health`);
      if (res.ok) return true;
    } catch {
      // Not ready yet
    }
    await new Promise((r) => setTimeout(r, 500));
  }
  return false;
}

// Start backend process
let backendProcess = null;
if (!skipBackend) {
  // Check for required environment variables
  const REQUIRED_ENV = ["PGHOST", "PGPORT", "PGDATABASE", "PGUSER"];
  const missing = REQUIRED_ENV.filter((v) => !process.env[v]);
  if (missing.length > 0) {
    console.warn(`${C.yellow}Warning: Missing env vars: ${missing.join(", ")}${C.reset}`);
    console.warn(`${C.dim}Backend may fail. Run from props/ direnv shell.${C.reset}`);
  }

  const backendRlocation = process.env.PROPS_BACKEND_CLI_RLOCATION;
  const runfilesDir = process.env.JS_BINARY__RUNFILES;
  if (!backendRlocation || !runfilesDir) {
    throw new Error("Bazel did not provide the backend CLI runfiles path");
  }
  const backendBin = resolve(runfilesDir, backendRlocation);
  if (!existsSync(backendBin)) {
    throw new Error(`Backend CLI runfile was not found: ${backendBin}`);
  }
  const backendEnv = {
    ...process.env,
    RUNFILES_DIR: runfilesDir,
    JAVA_RUNFILES: runfilesDir,
  };
  // Use the same runfiles tree for the Python child as for this JS launcher.
  delete backendEnv.RUNFILES_MANIFEST_FILE;
  delete backendEnv.RUNFILES_MANIFEST_ONLY;

  backendProcess = spawn(backendBin, ["serve", "--host", "127.0.0.1", "--port", String(BACKEND_PORT)], {
    stdio: ["ignore", "pipe", "pipe"],
    env: backendEnv,
  });

  backendProcess.stdout.on("data", (d) => prefixLines("backend", C.cyan, d));
  backendProcess.stderr.on("data", (d) => prefixLines("backend", C.cyan, d));

  backendProcess.on("error", (err) => {
    console.error(`${C.cyan}[backend]${C.reset} Failed to start: ${err.message}`);
  });

  backendProcess.on("exit", (code, signal) => {
    if (signal !== "SIGTERM" && signal !== "SIGINT" && code !== 0) {
      console.error(`${C.cyan}[backend]${C.reset} Process exited (code: ${code})`);
    }
  });
}

// Vite follows the source links into the workspace, which has neither the npm packages nor the
// generated files that Bazel puts beside those links. Tailwind resolves CSS imports itself and reads
// NODE_PATH as it loads.
process.env.NODE_PATH = [resolve(root, "node_modules"), resolve(root, "../../node_modules"), process.env.NODE_PATH]
  .filter(Boolean)
  .join(delimiter);
const { default: tailwindcss } = await import("@tailwindcss/vite");
const workspaceRoot = dirname(realpathSync(join(root, "index.html")));
const bazelInputs = {
  name: "bazel-inputs",
  enforce: "pre",
  resolveId(source, importer, options) {
    if (!importer || importer.includes("/node_modules/")) return null;
    if (/^[@\w]/.test(source)) return this.resolve(source, join(root, "index.html"), { ...options, skipSelf: true });
    if (!source.startsWith(".")) return null;
    const file = resolve(dirname(importer), source);
    const generated = join(root, relative(workspaceRoot, file));
    return !existsSync(file) && existsSync(generated) ? generated : null;
  },
};

const backend = `http://127.0.0.1:${BACKEND_PORT}`;
const server = await createServer({
  configFile: false,
  root,
  cacheDir: mkdtempSync(join(tmpdir(), "props-vite-")),
  plugins: [
    bazelInputs,
    tailwindcss(),
    {
      // The page names the compiled entry that the bundle uses. Serve the source, so that edits show.
      name: "source-entry",
      transformIndexHtml: { order: "pre", handler: (html) => html.replace("/src/main.js", "/src/main.tsx") },
    },
  ],
  optimizeDeps: { entries: ["src/main.tsx"] },
  resolve: { extensions: [".tsx", ".ts", ".mjs", ".js", ".json"] },
  server: {
    host: HOST,
    port: FRONTEND_PORT,
    strictPort: true,
    proxy: { "^/(api|auth)(/|$)": backend },
    fs: { strict: false }, // Sources and packages lie outside `root`.
  },
});

// Handle shutdown even while the child is still starting.
async function shutdown() {
  console.log("\nShutting down...");
  if (backendProcess && !backendProcess.killed) {
    backendProcess.kill("SIGTERM");
  }
  await server.close();
  process.exit(0);
}

process.once("SIGINT", shutdown);
process.once("SIGTERM", shutdown);

const backendHealthy = skipBackend || (await waitForBackend());
await server.listen();
console.log(`\n${"=".repeat(50)}`);
console.log(`${C.green}Dev servers ready:${C.reset}`);
console.log(`  Frontend: http://${HOST}:${FRONTEND_PORT}/`);
if (!skipBackend) {
  const status = backendHealthy ? `${C.green}(healthy)${C.reset}` : `${C.yellow}(starting...)${C.reset}`;
  console.log(`  Backend:  ${backend}/ ${status}`);
}
console.log(`${"=".repeat(50)}\n`);
