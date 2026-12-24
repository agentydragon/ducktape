# Page startup model

Runs small modules in the CoreJS world of one modeled Chromium page. The values come from an Excalidraw page that is no
longer in this repository, so treat them as test input, not as facts about a current app.

- [`PageStartup/Page.lean`](PageStartup/Page.lean) composes the page: DOM features, declared globals and host promises.
- `*Test.lean` cover the browser and ECMAScript operations the runtime models, such as `MutationObserver` and
  `Function.prototype.bind`. `*_differential_test.mjs` compare numbers and text with Node.
- `:page_startup_runner ENTRY.js` traces one entry module and reports how startup ends.
