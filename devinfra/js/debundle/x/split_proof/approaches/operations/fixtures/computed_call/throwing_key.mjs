import "./host.mjs";

globalThis.key = () => {
  process.stdout.write("call key\n");
  throw new RangeError("host stopped key evaluation");
};
