const names = ["alpha", "beta"];
const prefix = "item";
class Catalog {
  static [prefix + "Count"] = names.length;
  static label = Catalog.itemCount + " items";
  *[Symbol.iterator]() {
    for (const name of names) yield name;
  }
  get [Symbol.toStringTag]() {
    return "Catalog";
  }
}
const empty = {};
export { Catalog, empty, names };
