export const read = () => late;
export { read as capture };
const early = read();
var late = 3;
late = 5;
export { early };
