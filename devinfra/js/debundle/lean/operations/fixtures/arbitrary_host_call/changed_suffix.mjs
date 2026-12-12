/* global runtimeHost */
function register(callback) {
  return runtimeHost.register(callback);
}
const state = { value: 1 };
const read = () => state.value;
const answer = register(read);
state.value = 9;
export const observed = answer * 3;
export const callbackValue = runtimeHost.finish();
