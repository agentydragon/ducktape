let balance = 2;
const credit = (amount) => {
  balance += amount;
};
// eslint-disable-next-line no-unused-vars -- Pin the side effect by its binding.
const posted = credit(3);
const snapshot = balance;
export { balance as total, balance as available, credit, snapshot };
