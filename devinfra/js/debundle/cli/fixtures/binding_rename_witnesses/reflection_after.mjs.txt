export function make(other) {
  function inner(other) {
    return other + other;
  }
  return inner;
}

export function inferred() {
  const afterName = () => 1;
  return afterName;
}

export function tdz() {
  try {
    return afterInitialization;
  } catch (error) {
    return error.message;
  }
  let afterInitialization = 1;
}
