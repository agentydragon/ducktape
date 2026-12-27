let x = 0;
let y = 0;

function make(offset) {
  return (value) => {
    x = value + offset;
  };
}

function fail(value, reason) {
  try {
    throw reason;
  } finally {
    y = value;
  }
}

function shadow(x) {
  return (step) => (x += step);
}

function read() {
  return [x, y];
}

export { x as left, y as right, make, fail, shadow, read };
