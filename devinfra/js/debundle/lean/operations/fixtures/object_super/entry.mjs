const base = {
  greet() {
    return "base " + this.name;
  },
  name: "plain",
};
const child = {
  greet() {
    return super.greet() + "/child";
  },
  deferred() {
    return () => super.greet();
  },
  rename(name) {
    super.name = name;
    return this.name;
  },
};
Object.setPrototypeOf(child, base);
const greeting = child.greet();
export { base, child, greeting };
