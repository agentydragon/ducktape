const base = {
  greet() {
    return "base " + this.name;
  },
  name: "plain",
  get score() {
    return this.seed + 1;
  },
  set score(value) {
    this.seen = value;
  },
};
const child = {
  greet() {
    return super.greet() + "/child";
  },
  deferred() {
    return () => super.greet();
  },
  adjust(delta) {
    const before = super.score;
    super.score = before + delta;
    return before;
  },
  rename(name) {
    super.name = name;
    return this.name;
  },
};
Object.setPrototypeOf(child, base);
const greeting = child.greet();
export { base, child, greeting };
