import { reader, readerAlias, value } from "./entry.mjs";

console.log(reader === readerAlias, reader.name, reader(), value, reader.toString());
