// Run with a fresh relay data directory and the loopback SSH fixture:
//   ./tools/build-web.sh
//   (cd tools/e2esshd && go run . 22356)
//   export MOTTY_TOKEN="$(openssl rand -hex 32)"  # share with the test process
//   go run ./cmd/motty-relay -listen 127.0.0.1:18356 -shell=false -allow 127.0.0.1:22356 -data "$(mktemp -d)"
//   NODE_PATH=../viva/tools/webcheck/node_modules node tools/e2e/web_terminal_completion.cjs
// Uses the Playwright installation from Viva's browser gate.
const assert = require('node:assert/strict');
const { chromium } = require('playwright');

async function run(browser) {
  const page = await browser.newPage({
    locale: 'en-US', viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2,
  });
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.addInitScript(() => {
    // Observe only canvases that paint shell candidates. Font measurement and
    // unrelated image operations may legitimately read their own pixels.
    const proto = CanvasRenderingContext2D.prototype;
    const { fillText, getImageData } = proto;
    const rows = new WeakSet();
    window.candidates = new Set();
    window.readbacks = 0;
    window.promptSeen = false;
    proto.fillText = function (text, ...args) {
      if (text.includes('tester@e2e')) window.promptSeen = true;
      for (const match of text.matchAll(/motty-completion-candidate-(\d{3})/g)) {
        rows.add(this);
        window.candidates.add(match[1]);
      }
      return fillText.call(this, text, ...args);
    };
    proto.getImageData = function (...args) {
      if (rows.has(this)) window.readbacks++;
      return getImageData.apply(this, args);
    };
  });

  const url = new URL('http://127.0.0.1:18356/full.html?viva-renderer=webgl2');
  assert.ok(process.env.MOTTY_TOKEN, 'Set MOTTY_TOKEN for both the relay and this test');
  url.searchParams.set('token', process.env.MOTTY_TOKEN);
  await page.goto(url.href);
  const search = await page.getByLabel('Search', { exact: true }).boundingBox();
  await page.mouse.click(search.x + search.width / 2, search.y + search.height / 2);
  await page.keyboard.insertText('tester@127.0.0.1:22356');
  await page.keyboard.press('Enter');
  await page.getByLabel('Connect Once', { exact: true }).evaluate(button => button.click());
  await page.getByLabel('Password', { exact: true }).waitFor();
  await page.keyboard.insertText('secret');
  await page.keyboard.press('Enter');
  await page.waitForFunction(() => window.promptSeen);

  // Bash generates the list on the remote PTY. One Tab must reach Readline
  // even though the workbench also offers local command suggestions.
  await page.keyboard.insertText(`bind 'set show-all-if-ambiguous on'; complete -W "$(printf 'motty-completion-candidate-%03d ' {1..80})" mprobe`);
  await page.keyboard.press('Enter');
  await page.keyboard.type('mprobe mo');
  await page.keyboard.press('Tab');
  await page.waitForFunction(() => window.candidates.size === 80);
  assert.equal(await page.evaluate(() => document.documentElement.dataset.vivaRenderer), 'webgl2');
  assert.equal(await page.evaluate(() => window.readbacks), 0, 'shell completion rows read back into WASM');
  assert.deepEqual(errors, []);
  console.log('WebGL2 drew all 80 SSH completion candidates without Canvas readback');
}

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROME });
  try {
    await run(browser);
  } finally {
    await browser.close();
  }
})();
