function invoice() {
  return 200;
}

export function dispatch(command) {
  return command === invoice.name ? invoice() : 404;
}

export const initialStatus = dispatch("invoice");
