const order = ["S"];
export default class Boot {
  static {
    order.push("C");
  }
}
const after = order.push("Z");
export { order, after };
