let total = 0;
if (total === 0) {
  total += 1;
}
try {
  total += 2;
} finally {
  total += 3;
}
for (let index = 0; index < 2; index++) {
  total += index;
}
export { total };
