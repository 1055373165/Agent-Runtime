#!/usr/bin/env node
import fs from "node:fs";
import path from "node:path";

function parseArgs(argv) {
  const args = { url: "", outDir: ".", timeoutMs: 20000 };
  for (let i = 2; i < argv.length; i++) {
    if (argv[i] === "--url" && argv[i + 1]) {
      args.url = argv[++i];
    } else if (argv[i] === "--out-dir" && argv[i + 1]) {
      args.outDir = argv[++i];
    } else if (argv[i] === "--timeout-ms" && argv[i + 1]) {
      args.timeoutMs = Number(argv[++i]) || 20000;
    }
  }
  return args;
}

async function main() {
  const started = Date.now();
  const args = parseArgs(process.argv);

  if (!args.url) {
    console.log(
      JSON.stringify({
        name: "playwright-ui",
        kind: "ui",
        passed: false,
        duration_ms: Date.now() - started,
        summary: "Missing required --url argument",
        artifacts: [],
      })
    );
    process.exit(1);
  }

  let playwright;
  try {
    playwright = await import("playwright");
  } catch {
    console.log(
      JSON.stringify({
        name: "playwright-ui",
        kind: "ui",
        passed: false,
        duration_ms: Date.now() - started,
        summary:
          "Playwright package not installed. Install with `npm i -D playwright && npx playwright install chromium`.",
        artifacts: [],
      })
    );
    process.exit(1);
  }

  fs.mkdirSync(args.outDir, { recursive: true });
  const screenshotPath = path.resolve(args.outDir, "ui-verification.png");
  const consoleErrors = [];
  const pageErrors = [];
  const failedRequests = [];

  const browser = await playwright.chromium.launch({ headless: true });
  try {
    const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    const page = await context.newPage();

    page.on("console", (msg) => {
      if (msg.type() === "error") consoleErrors.push(msg.text());
    });
    page.on("pageerror", (err) => {
      pageErrors.push(err.message);
    });
    page.on("response", (res) => {
      if (res.status() >= 400) {
        failedRequests.push(`${res.status()} ${res.url()}`);
      }
    });

    const resp = await page.goto(args.url, {
      waitUntil: "networkidle",
      timeout: args.timeoutMs,
    });
    await page.screenshot({ path: screenshotPath, fullPage: true });

    const statusOk = resp !== null && resp.status() < 400;
    const passed =
      statusOk &&
      consoleErrors.length === 0 &&
      pageErrors.length === 0 &&
      failedRequests.length === 0;

    const summary = passed
      ? `Verified ${args.url} (HTTP ${resp.status()}, 0 console errors, 0 failed assets)`
      : JSON.stringify({
          httpStatus: resp ? resp.status() : 0,
          consoleErrors,
          pageErrors,
          failedRequests,
        });

    console.log(
      JSON.stringify({
        name: "playwright-ui",
        kind: "ui",
        passed,
        duration_ms: Date.now() - started,
        summary,
        artifacts: [screenshotPath],
      })
    );
    process.exit(passed ? 0 : 1);
  } finally {
    await browser.close();
  }
}

main().catch((err) => {
  console.log(
    JSON.stringify({
      name: "playwright-ui",
      kind: "ui",
      passed: false,
      duration_ms: 0,
      summary: String(err),
      artifacts: [],
    })
  );
  process.exit(1);
});
