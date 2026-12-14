import { first, record, setValue, value } from "./interaction.mjs";
function writer(next) {
  setValue(next);
  record("writer");
}
const result = first(writer);
export const finalValue = result;
export const afterValue = value;
