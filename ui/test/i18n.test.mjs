import { after, test } from "node:test";
import assert from "node:assert/strict";
import { getLanguage, setLanguage, t } from "../src/i18n.ts";
import zhCN from "../src/locales/zh-CN.json" with { type: "json" };

const original = getLanguage();
after(() => setLanguage(original));

test("Chinese and English switch immediately in both directions", () => {
  setLanguage("zh-CN");
  assert.equal(t("Settings"), "设置");
  assert.equal(t("Granado Espada"), "卓越之剑");
  setLanguage("en");
  assert.equal(t("Settings"), "Settings");
  setLanguage("zh-CN");
  assert.equal(t("Settings"), "设置");
});

test("translation preserves interpolated names, addresses and replacement characters", () => {
  setLanguage("zh-CN");
  assert.equal(t("Boost {0}", ["ge.exe $& {1}"]), "加速 ge.exe $& {1}");
  assert.equal(t("Normal route {0} ms", [42]), "直连延迟 42 ms");
  assert.equal(t("Normal route 42 ms"), "直连延迟 42 ms");
  assert.equal(t("Which server GE is on, where it is, and how the direct route to it behaves."), "查看 GE 当前连接的服务器、位置和直连质量。");
});

test("unknown messages and technical units survive the dynamic message matcher", () => {
  setLanguage("zh-CN");
  for (const text of ["ms", "Mbit/s", "ge.exe", "203.0.113.10:9059", "Chris", "M70,48 L730,48", "An unknown system error"]) {
    assert.equal(t(text), text);
  }
  assert.equal(t(null), "");
  assert.equal(t("{0}s", [3]), "3秒");
});

test("every translated message has valid placeholders and falls back to English", () => {
  for (const [key, value] of Object.entries(zhCN)) {
    assert.equal(typeof value, "string", key);
    assert.ok(value.length > 0, key);
    const sourceTokens = new Set(key.match(/\{\d+\}/g));
    for (const token of value.match(/\{\d+\}/g) ?? []) assert.ok(sourceTokens.has(token), `${key}: ${token}`);
    setLanguage("en");
    assert.equal(t(key), key);
  }
});
