// Screenshots of the main views, for eyeballing the UI against a running app.
// Usage: node scripts/shots.mjs [baseUrl] [outDir]
import { chromium } from "playwright";

const base = process.argv[2] ?? "http://127.0.0.1:8080/";
const out = process.argv[3] ?? "/tmp/snowstate-shots";
const browser = await chromium.launch();
const page = await browser.newPage({ viewport: { width: 1600, height: 1000 }, deviceScaleFactor: 1 });
const errors = [];
page.on("pageerror", (e) => errors.push(String(e)));
page.on("console", (m) => m.type() === "error" && errors.push(m.text()));

async function shot(name, hash, wait = 2500, selector = null) {
  await page.goto(`${base}#/${hash}`);
  if (selector) await page.waitForSelector(selector, { timeout: 30000 }).catch(() => {});
  await page.waitForTimeout(wait);
  await page.screenshot({ path: `${out}/${name}.png` });
}

const params = new URLSearchParams(process.env.SHOT_HASH ?? "");
await shot("timeline", params.toString(), 1500, "circle.dot");
// Open the most recent version dot.
const dots = page.locator("circle.dot");
if (await dots.count()) {
  await dots.last().click();
  await page.waitForTimeout(3500);
  await page.screenshot({ path: `${out}/version.png` });
}
await shot("estate", `${params}&view=estate`, 3500);
await shot("inventory", `${params}&view=inventory`, 1500, ".inv tbody tr");
console.log(JSON.stringify({ errors }, null, 1));
await browser.close();
