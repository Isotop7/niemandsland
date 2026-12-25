/*
 * Demo mode bootstrap: replaces Web Bluetooth with the mock stack before
 * app.js boots. The page template still marks the body with data-demo="on"
 * and shows the demo notice; the mock itself lives in demo-mock.js.
 */
(function () {
  if (window.DemoMock) window.DemoMock.install();
})();
