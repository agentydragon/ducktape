const A = { name: "a", peer: () => B.name };
const B = { name: "b", from: A.name };
const A2 = { name: "a2", from: B.name };
export const result = [A.peer(), B.from, A2.from].join();
