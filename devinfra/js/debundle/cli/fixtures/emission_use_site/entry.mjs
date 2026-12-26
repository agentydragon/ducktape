function decorateMember(target, key) {
  const original = target[key];
  target[key] = function () {
    return original() + "!";
  };
}
class Greeting {
  greet() {
    return "hi";
  }
}
decorateMember(Greeting.prototype, "greet");
export { Greeting };
