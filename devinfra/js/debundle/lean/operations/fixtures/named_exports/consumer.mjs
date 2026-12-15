import { publicHelper, anotherName, factor, kept } from "./entry.mjs";

export const names = Object.keys(await import("./entry.mjs"));
export const result = [publicHelper === anotherName, publicHelper(7), anotherName(2), factor, kept];
