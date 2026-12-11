console.log("before");
class Catalog {
  static create() {
    return new Catalog();
  }
  *[Symbol.iterator]() {
    yield "png";
    yield "avif";
  }
}
console.log([...Catalog.create()].join(","), Catalog.prototype[Symbol.iterator].name);
export { Catalog };
