function copyThenOverride(params) {
  return { ...params, error: () => params.error };
}

function overrideThenCopy(params) {
  return { error: () => params.error, ...params };
}

export const api = { copyThenOverride, overrideThenCopy };
