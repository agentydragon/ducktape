function EBt(x) {
  return x + 1;
}
function UBt(x) {
  return EBt(x);
}
function VBt(x) {
  return UBt(x) * 2;
}
console.log(UBt(41), VBt(20));
export { EBt, UBt, VBt };
