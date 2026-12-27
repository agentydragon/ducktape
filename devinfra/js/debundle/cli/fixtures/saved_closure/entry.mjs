const original = { value: "before" };
const cell = { value: original };
const alias = cell;
const written = { value: "after" };
let queuedRead;
const events = [];
const stop = { kind: "saved-writer-stop" };

const reader = () => {
  queuedRead = alias.value;
  events.push("read");
};

const writer = () => {
  alias.value = written;
  events.push("write");
  queueMicrotask(reader);
  throw stop;
};

const saved = writer;

export function exercise() {
  const savedIdentity = saved === writer;
  const before = cell.value;
  events.push("call");
  let caught;
  try {
    saved();
  } catch (error) {
    caught = error;
    events.push(error === stop ? "throw:expected" : "throw:other");
  }
  return new Promise((resolve) => {
    queueMicrotask(() =>
      resolve({
        aliasIsCell: alias === cell,
        savedIsWriter: savedIdentity,
        beforeIsOriginal: before === original,
        currentIsWritten: cell.value === written,
        readIsWritten: queuedRead === written,
        currentValue: cell.value.value,
        readValue: queuedRead?.value,
        caughtStop: caught === stop,
        events: [...events],
      })
    );
  });
}
