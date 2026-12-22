class Worker {
  async run() {
    return await Promise.resolve(42);
  }
}
export { Worker };
