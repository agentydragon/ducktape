import { Point, describe, table } from "./entry.mjs";
import * as entry from "./entry.mjs";

console.log(JSON.stringify(globalThis.registry));
console.log(JSON.stringify(table), table.map(describe).join(" "));
console.log(table === entry.table, describe === entry.describe, Point === entry.Point);
const point = new Point(3).double();
console.log(point.x, point instanceof Point, point.double === Point.prototype.double);
