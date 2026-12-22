export class Pocket {
  constructor(item) {
    this.item = item;
  }

  swap(next) {
    const previous = this.item;
    this.item = next;
    return previous;
  }
}

export const PocketType = Pocket;
export const initial = new PocketType({ id: 1 });
