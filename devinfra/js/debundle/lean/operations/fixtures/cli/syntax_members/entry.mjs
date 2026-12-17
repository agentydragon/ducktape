class Counter {
  constructor() {
    this.value = 1;
  }
  setup() {
    this.value = 2;
  }
  open() {
    this.value++;
  }
  tick() {
    this.value *= 2;
  }
  close(amount) {
    return this.value + amount;
  }
  reset() {
    this.value = 0;
  }
}

const widget = (props) => ({
  kind: "widget",
  debug: true,
  ...props,
  render: () => props.title,
});

export { Counter, widget };
