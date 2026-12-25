const source_value = "outer";

function localValue() {
  let source_value = "inner";
  return source_value;
}

function labeledValue() {
  source_value: for (;;) {
    break source_value;
  }
  return source_value;
}

export { source_value, localValue, labeledValue };
