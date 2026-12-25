import { register } from "./host.mjs";
import { advance, read } from "./counter.mjs";

register(read);
advance();
