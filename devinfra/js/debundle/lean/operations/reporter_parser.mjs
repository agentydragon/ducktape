// Install the returned parser at both reader call sites: exception frames and
// the registry stack keys. Each deployment resolver supplies {url, sha256}
// from the installed build, keyed by the module path in the Operations verdict.
export function reporterParser(parse, frameMap, deployment) {
  function resolve(digests, artifact) {
    const urls = new Map();
    const seen = new Set();
    for (const [module, digest] of Object.entries(digests)) {
      const { url, sha256 } = artifact(module);
      if (digest !== sha256) throw new Error("stale frame map for " + module);
      if (seen.has(url)) throw new Error("ambiguous deployment URL: " + url);
      seen.add(url);
      urls.set(module, url);
    }
    return urls;
  }
  const sources = resolve(frameMap.sources, deployment.source);
  const outputs = resolve(frameMap.outputs, deployment.output);
  function location(site, urls) {
    if (!urls.has(site.module)) throw new Error("unbound module: " + site.module);
    return { filename: urls.get(site.module), lineno: site.lineno, colno: site.colno };
  }
  const key = ({ filename, lineno, colno }) => JSON.stringify([filename, lineno, colno]);
  const table = new Map();
  const targets = new Set();
  for (const { from, to } of frameMap.sites) {
    const emitted = key(location(from, outputs));
    const original = location(to, sources);
    if (table.has(emitted) || targets.has(key(original))) throw new Error("ambiguous constructor site");
    targets.add(key(original));
    table.set(emitted, { original, emittedName: from.function, originalName: to.function });
  }
  return (...args) =>
    parse(...args).map((frame) => {
      const mapping = table.get(key(frame));
      if (!mapping) return frame;
      const result = { ...frame, ...mapping.original };
      if (mapping.originalName && mapping.emittedName === frame.function) result.function = mapping.originalName;
      return result;
    });
}
