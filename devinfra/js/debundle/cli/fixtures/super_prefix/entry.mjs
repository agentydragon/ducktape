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
class Selecting extends Base {
  constructor(input, read = () => input) {
    if (typeof input === "string") super(input);
    else {
      const { value, late, ...others } = input;
      if (late) {
        const text = `late ${value}`;
        super(text);
        this.text = text;
      } else super(value);
      this.others = others;
    }
    this.same = read() === input;
  }
}
export { Branching, EarlyThis, Guarded, Selecting, log };
