const { source_value } = { source_value: "A" };

function readRecord(input) {
  return { source_value, received: input.source_value };
}

export { source_value, readRecord };
