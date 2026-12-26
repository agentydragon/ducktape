export const base = 3;
export const flags = [1 << 5, (1 << 5) | 1];
export const selected = base & flags[1];
