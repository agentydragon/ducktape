const records = [];

export function append(record) {
  records.push(record);
  return records.length;
}
