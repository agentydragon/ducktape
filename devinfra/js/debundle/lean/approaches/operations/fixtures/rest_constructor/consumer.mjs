import { Widget } from "./entry.mjs";
const show = (widget) => console.log(widget.a, widget.b, JSON.stringify(widget.options));
show(new Widget());
show(new Widget({ b: 2, c: 3 }));
// Property reads and defaults run before the rest copy reads the remaining keys.
show(
  new Widget({
    get a() {
      console.log("read a");
      return undefined;
    },
    get c() {
      console.log("read c");
      return 3;
    },
  })
);
try {
  new Widget(null);
} catch (error) {
  console.log(error.name);
}
