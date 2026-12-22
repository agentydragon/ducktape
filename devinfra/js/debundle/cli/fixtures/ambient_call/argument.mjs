Object.defineProperty(globalThis, "xyzzy", {
  get() {
    process.stdout.write("read xyzzy\n");
    return 42;
  },
});
