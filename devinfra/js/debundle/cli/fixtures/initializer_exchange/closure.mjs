var rangeIncludesValue = (value, [lo, hi]) => value >= lo && value <= hi;
var mockDateTime = null;
export const result = rangeIncludesValue(2, [1, 3]) && mockDateTime === null;
