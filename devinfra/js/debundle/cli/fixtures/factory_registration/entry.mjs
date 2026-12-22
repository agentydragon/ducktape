const label = "feature";
const table = {
  register(key, callback) {
    this[key] = callback;
    this.registered = callback;
  },
};

table.build = function (calls, input) {
  calls.count++;
  return { owner: this, input, label };
};
table.register("inline", function (input) {
  return { owner: this, input, label };
});
table.other = function () {
  return this.inline;
};

function makeFeature(factories) {
  const calls = { count: 0 };
  let cached;
  return {
    calls,
    factories,
    request(input) {
      if (!cached) cached = factories.build(calls, input);
      return cached;
    },
  };
}

export const feature = makeFeature(table);
