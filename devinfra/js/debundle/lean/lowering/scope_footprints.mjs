const set = (a) => new Set(a);
const missing = (need, have) => [...need].filter((x) => !have.has(x));

/** Independent oracle from eslint-scope's resolved references and the JS model's unit boundaries. */
export function scopeFootprints(scopes, units) {
  // eslint-scope uses the same scope type for both kinds of initializer. Its
  // block is the initializer expression, not the whole field (keys are eager).
  const instanceValues = new WeakSet();
  for (const scope of scopes.scopes) {
    if (scope.type !== "class") continue;
    for (const field of scope.block.body.body)
      if (field.type === "PropertyDefinition" && !field.static && field.value) instanceValues.add(field.value);
  }
  const find = (pos) => {
    let lo = 0;
    let hi = units.length - 1;
    while (lo <= hi) {
      const mid = (lo + hi) >> 1;
      if (pos < units[mid].start) hi = mid - 1;
      else if (pos >= units[mid].end) lo = mid + 1;
      else return mid;
    }
    return -1;
  };
  const oracle = units.map(() => ({ free: new Set(), eager: new Set() }));
  for (const scope of scopes.scopes) {
    for (const ref of scope.references) {
      if (ref.init) continue;
      const i = find(ref.identifier.start);
      if (i < 0) continue;
      const v = ref.resolved;
      if (v && v.scope.type !== "global" && v.scope.type !== "module") continue;
      let deferred = false;
      for (let s = ref.from; s && s.type !== "module" && s.type !== "global"; s = s.upper) {
        if (s.type === "function" || (s.type === "class-field-initializer" && instanceValues.has(s.block))) {
          deferred = true;
          break;
        }
      }
      const name = ref.identifier.name;
      oracle[i].free.add(name);
      if (!deferred) oracle[i].eager.add(name);
    }
  }
  return oracle;
}

// One eager occurrence suffices, even when the same name is also used lazily.
export function compareReads({ free, eager }, { rawEager, rawLazy }) {
  const lean = set([...rawEager, ...rawLazy]);
  return { miss: missing(free, lean), missE: missing(eager, set(rawEager)), extra: missing(lean, free) };
}
