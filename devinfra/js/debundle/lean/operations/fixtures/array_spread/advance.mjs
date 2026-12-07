const videoExtensions = ["mp4", "webm"];
const imageExtensions = ["png", "jpeg"];
const searchPrefixes = ["name:", "path:"];
const marker = ":";
const version = 7;
const formats = [...videoExtensions, ...imageExtensions];
const prefixes = ["date:", ...searchPrefixes];
export { formats, marker, prefixes, version };
