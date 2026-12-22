import { B, double, make, read } from "./entry.mjs";
console.log(double.name, B.name, make.name, read.name, double(2), new B(2).v, read());
