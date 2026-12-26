import { basename as pathBase } from "node:path";
const pathname = "/tmp/example";
function readBase() {
  return pathBase(pathname);
}
export { pathBase, readBase };
