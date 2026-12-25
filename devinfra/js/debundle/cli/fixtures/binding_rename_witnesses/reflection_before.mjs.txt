export function make(value) {
  function inner(other) {
    return value + other;
  }
  return inner;
}

export function inferred() {
  const beforeName = () => 1;
  return beforeName;
}

export function tdz() {
  try {
    return beforeInitialization;
  } catch (error) {
    return error.message;
  }
  let beforeInitialization = 1;
}
