class Failure extends Error {
  constructor(message) {
    super(message);
    Object.setPrototypeOf(this, new.target.prototype);
    this.name = new.target.name;
  }
}
class Timeout extends Failure {}
function Made(kind) {
  if (!new.target) return new Made("called");
  this.kind = kind;
}
class Box {
  constructor() {
    const read = () => new.target;
    this.made = read();
  }
}
class Crate extends Box {}
const made = Made();
const startup = [made.kind, made instanceof Made, new Crate().made === Crate, new Box().made === Box];
export { Box, Crate, Failure, Made, Timeout, made, startup };
