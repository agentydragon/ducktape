function id(f) {
  return f();
}
export const early = id(() => later);
export const later = "later";
