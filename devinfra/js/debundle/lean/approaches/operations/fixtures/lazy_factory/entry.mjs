const label = "feature";
const factories = {
  build(calls, input) {
    calls.count++;
    return { owner: this, input, label };
  },
};

function register(table) {
  const calls = { count: 0 };
  let cached;
  return {
    calls,
    table,
    request(input) {
      if (!cached) cached = table.build(calls, input);
      return cached;
    },
  };
}

export const feature = register(factories);
