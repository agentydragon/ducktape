const log = [];
class Base {
  constructor(value) {
    log.push("base " + value);
    this.value = value;
  }
}
class Guarded extends Base {
  constructor(options) {
    let label;
    if (options.strict) {
      if (!options.name) throw new TypeError("name required");
    } else {
      log.push("lenient");
      label = `item-${options.id}`;
    }
    super(label ?? options.name);
    this.label = label;
  }
}
class Branching extends Base {
  constructor(flag) {
    if (flag) {
      log.push("then");
      super("then");
    } else {
      log.push("else");
      super("else");
    }
    this.flag = flag;
  }
}
class EarlyThis extends Base {
  constructor(touch) {
    // eslint-disable-next-line no-this-before-super -- Exercise the ReferenceError.
    if (touch) this.early = true;
    super("late");
  }
}
export { Branching, EarlyThis, Guarded, log };
