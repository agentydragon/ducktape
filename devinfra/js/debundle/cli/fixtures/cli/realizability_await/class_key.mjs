class Worker {
  [await Promise.resolve("run")]() {}
}
export { Worker };
