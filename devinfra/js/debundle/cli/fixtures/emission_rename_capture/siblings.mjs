const source_value = "A";
function read(value) {
  const first = () => source_value;
  const second = (taken_name) => taken_name;
  return first(value) + second(value);
}
export { source_value, read };
