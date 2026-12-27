const source_value = "A";
function read(value) {
  const first = (taken_name) => source_value + taken_name;
  const second = (taken_name) => taken_name;
  return first(second(value));
}
export { source_value, read };
