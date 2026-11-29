// Browser checks for localization and TCP-only profiles. Uses a separate
// real-mode app without a service or capture, so no game or relay is needed.
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const APP = process.env.LOWPATH_E2E_APP || path.join(ROOT, "bin", "lowpath.exe");
const OUT = path.join(ROOT, "e2e", "out", "localization");

test("Chinese settings, bilingual search and TCP-only game support", { timeout: 90_000 }, async (t) => {
  fs.mkdirSync(OUT, { recursive: true });
  const data = fs.mkdtempSync(path.join(OUT, "state-"));
  const app = spawn(APP, ["-headless", "-no-elevate", "-no-service", "-addr", "127.0.0.1:0", "-data", data], { windowsHide: true, cwd: ROOT });
  let browser;
  t.after(async () => {
    if (browser) await browser.close();
    app.kill();
  });
  const link = await new Promise((resolve, reject) => {
    let output = "";
    const timeout = setTimeout(() => reject(new Error("No app launch link within 15 seconds")), 15_000);
    t.after(() => clearTimeout(timeout));
    const read = (chunk) => {
      output += chunk;
      const match = output.match(/Open the UI \(this link works once\): (http:\/\/[^\s]+)/);
      if (match) { clearTimeout(timeout); resolve(match[1]); }
    };
    app.stdout.on("data", read);
    app.stderr.on("data", read);
    app.on("error", reject);
    app.on("exit", (code) => reject(new Error(`App exited before launch: ${code}\n${output}`)));
  });
  browser = await chromium.launch({ channel: "msedge", headless: true });
  const context = await browser.newContext({ viewport: { width: 1100, height: 720 }, locale: "zh-CN" });
  const page = await context.newPage();
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await page.goto(link);
  await page.getByRole("heading", { name: "你的游戏", exact: true }).waitFor();
  assert.equal(await page.locator("html").getAttribute("lang"), "zh-CN");
  const games = await page.evaluate(async () => (await (await fetch("/api/bootstrap")).json()).games);
  const ge = games.find((game) => game.id === "granado-espada");
  assert.ok(ge);
  assert.ok(ge.processes.includes("ge.exe"));
  assert.equal(ge.transport, "tcp");
  assert.equal(ge.routable, false);
  for (const alias of ["卓越之剑", "创天", "Steam SEA", "Granado", "GE"]) {
    await page.getByRole("textbox", { name: "搜索游戏" }).fill(alias);
    await page.locator(".game-row").filter({ hasText: "卓越之剑" }).waitFor();
  }
  await page.locator(".game-row").filter({ hasText: "卓越之剑" }).click();
  await page.getByRole("heading", { name: "TCP 流量保持直连", exact: true }).waitFor();
  assert.equal(await page.locator(".boost-btn").count(), 0);
  await page.screenshot({ path: path.join(OUT, "granado-zh.png") });

  await page.getByRole("button", { name: "设置", exact: true }).click();
  await page.getByRole("tab", { name: "常规", exact: true }).click();
  await page.getByLabel("语言", { exact: true }).selectOption("en");
  await page.getByRole("heading", { name: "Settings", exact: true }).waitFor();
  assert.equal(await page.locator("html").getAttribute("lang"), "en");
  await page.reload();
  await page.getByRole("textbox", { name: "Search games" }).waitFor();
  assert.equal(await page.locator("html").getAttribute("lang"), "en");

  await page.getByRole("button", { name: "Settings", exact: true }).click();
  await page.getByRole("tab", { name: "General", exact: true }).click();
  await page.getByLabel("Language", { exact: true }).selectOption("zh-CN");
  await page.getByRole("heading", { name: "设置", exact: true }).waitFor();
  await page.getByRole("radio", { name: "浅色", exact: true }).click();
  await page.setViewportSize({ width: 920, height: 600 });
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
  await page.screenshot({ path: path.join(OUT, "settings-zh-light.png") });
  await page.getByRole("radio", { name: "深色", exact: true }).click();
  for (const tab of ["网络", "中继", "诊断", "优化", "高级"]) {
    await page.getByRole("tab", { name: tab, exact: true }).click();
    await page.getByRole("tabpanel").waitFor();
  }
  await page.getByRole("button", { name: "关闭设置", exact: true }).click();
  await page.reload();
  await page.getByRole("textbox", { name: "搜索游戏" }).waitFor();
  assert.equal(await page.locator("html").getAttribute("lang"), "zh-CN");
  assert.deepEqual(errors, []);
});
