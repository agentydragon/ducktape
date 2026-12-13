const saved = Uint8Array;

function invoke(callback) {
  callback();
}

function replacement(length) {
  if (this === undefined) throw "replacement";
  this.length = length + 10;
}

invoke(() => {
  Uint8Array = replacement;
});

const fresh = Uint8Array;
if (fresh !== replacement || fresh === saved) throw "stale lookup";
const bytes = new saved(1);
bytes[0] = 257;
if (bytes[0] !== 1 || bytes.constructor !== saved || saved.prototype.constructor !== saved) throw "lost intrinsic";
bytes.constructor = fresh;
if (bytes.constructor !== fresh || new saved(1).constructor !== saved) throw "shadow leaked";
if (new fresh(1).length !== 11) throw "wrong constructor";

export { saved, fresh };
