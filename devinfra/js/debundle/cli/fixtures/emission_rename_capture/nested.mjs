const source_value = "A";
function read(value) {
  const first = (taken_name) => source_value;
  const second = (taken_name) => taken_name;
  return first(value) + second(value);
}
export { source_value, read };
