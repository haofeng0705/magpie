// Run with Node's test runner and Playwright on the module path; see README.md.
// A skill's sheet shows its Markdown file in the GUI's language when the
// user presses Translate (/api/library/skills/translate,
// library.TranslateSkillFile). The sheet shows the translation where it
// showed the file, under a line that says a model translated it and where
// that is turned off; Original brings the file back, and Edit, Save and
// what the page sends keep the file as it is written. The page sends the
// skill's name, the file and the language, and nothing of the text.
// A translation on its way is abandoned when the sheet closes or shows
// another file, a failed one leaves the file with a line that says so, and
// nothing is offered for a file that isn't Markdown, in English, or with
// translation off. With nothing answered in Settings the press shows the
// question the listings show, and asks again once it is answered (a sheet
// closed since, or showing its text box, is asked nothing).
// Every language, a phone's width and a desk's, both engines; the control
// fits, and pressing it never scrolls the page. No backend: the API is
// faked here.
// MAGPIE_ASSETS picks another assets folder (the old code, to see it red).
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");
const { strings } = require("./strings.cjs");

const assets = path.resolve(process.env.MAGPIE_ASSETS || path.join(__dirname, "../assets"));
const { I18N } = strings();
const tr = (lang, key) => {
  if (lang === "en") return key;
  assert.equal(typeof I18N[lang][key], "string", `${lang} has no ${JSON.stringify(key)}`);
  return I18N[lang][key];
};
// what the page says of a translation, as abouts.js says it of the listings'
const saidIn = (lang) => tr(lang, "Translated by a model. {where} turns it off.").replace("{where}", ["Settings", "Models", "Advanced", "Translation"].map((k) => tr(lang, k)).join(" › "));
// the sheet's question, of its own (the listings ask another: translate-ask.test.cjs)
const askIn = (lang) => tr(lang, "Translate this file into this language with {model}?").replace("{model}", "gpt-5-mini");

const HOME = "/Users/refeccd";
const DIR = `${HOME}/.magpie/library/skills/writer`;
const agent = (id, name) => ({ id, name, icon: "", skills: `${HOME}/.${id}/skills` });
const SKILL = "---\nname: writer\ndescription: >\n  Write release notes\n  people read\n---\n\n# Writer\n\nUse **short** lines.\n\n## Steps\n\n- Read the file and keep the command, path and result in the answer.\n- Keep the diff in the answer.\n\n```sh\ngit log -1\n```\n\nSee [the guide](https://example.com/guide) for more.\n";
const NOTES = "# Notes\n\nKeep them short.\n";
// the model's answer: each heading marked, the rest as it is
const translated = (text) => text.replace(/^(#{1,6}) (.+)$/gm, "$1 $2（译）");
const lib = () => ({
  dir: `${HOME}/.magpie/library`, backups: `${HOME}/.magpie/backups`, home: HOME,
  agents: [agent("claude", "Claude Code")], instructions: { agents: [] }, servers: [], foundServers: [], projects: [], foundSkills: [], newSkills: [],
  skills: [
    { name: "writer", description: "Write release notes people read", kind: "folder", source: DIR, agents: ["claude"] },
    ...Array.from({ length: 30 }, (_, i) => ({ name: `z-reference-${i + 1}`, description: `A reference skill ${i + 1}`, kind: "folder", source: `${HOME}/.magpie/library/skills/z-reference-${i + 1}`, agents: [] })),
  ],
});
const settings = (lang, cur) => ({
  theme: "light", lang, tray: "panel", currency: "usd", textSize: 100, version: "0.1.400", dir: "~/.config/magpie", gateway: "http://127.0.0.1:3425",
  proxyNow: "none", proxySource: "none", visionModels: [], lanURLs: [], vision: "", imageGen: "", ...cur,
});

// seen: asks (what the page sent for a translation), posts (settings it
// saved), saves (skills/save), gate (a promise the translation waits for),
// mode: "ok", "fail" (the route fails), "ask" (the question is asked),
// "same" (the file has nothing to translate: it comes back as written) or
// "nomodel" (no model is set for translation). seen.model counts the
// asks the route makes at a model: only "ok" makes any.
function server(lang, seen, files) {
  const cur = { ...(seen.settings || {}) };
  const json = (route, data) => route.fulfill({ json: data });
  return async (route) => {
    const req = route.request(), url = new URL(req.url());
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"${lang}",theme:"light",web:true};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return json(route, { agents: [], profiles: [], settings: { lang, theme: "light" } });
    if (url.pathname === "/api/settings") {
      if (req.method() === "POST") {
        const body = JSON.parse(req.postData() || "{}");
        seen.posts.push(body);
        Object.assign(cur, body);
      }
      return json(route, settings(lang, cur));
    }
    if (url.pathname === "/api/library") return json(route, lib());
    if (url.pathname === "/api/library/skill") {
      const file = url.searchParams.get("file") || "SKILL.md";
      return json(route, { file, text: files[file], path: seen.path || DIR, files: Object.keys(files) });
    }
    if (url.pathname === "/api/library/skills/translate") {
      const body = req.postDataJSON();
      seen.asks.push(body);
      if (seen.mode === "fail") return route.fulfill({ status: 400, json: { error: "the model's reply was cut before the whole file was translated" } });
      if (seen.mode === "ask" && !cur.translateOK) return json(route, { text: "", ask: { model: "openai/gpt-5-mini" } });
      if (seen.mode === "same") return json(route, { text: files[body.file || "SKILL.md"] });
      if (seen.mode === "nomodel") return json(route, { text: "", nomodel: true });
      if (seen.gate) await seen.gate;
      seen.model = (seen.model || 0) + 1;
      try { await json(route, { text: translated(files[body.file || "SKILL.md"]) }); } catch {}
      return;
    }
    if (url.pathname === "/api/library/skills/note") return json(route, { ...lib(), result: { changed: ["claude"] } });
    if (url.pathname === "/api/library/skills/save") {
      seen.saves.push(req.postDataJSON());
      return json(route, { ...lib(), result: { changed: ["claude"] } });
    }
    if (url.pathname === "/api/plugins") return json(route, { plugins: [] });
    if (url.pathname === "/api/usage/quotas") return json(route, []);
    if (url.pathname === "/api/groups") return json(route, { groups: [] });
    if (url.pathname === "/api/providers") return json(route, { providers: [], gateway: { running: true } });
    if (url.pathname.startsWith("/api/")) return json(route, {});
    const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
    await route.fulfill({ body: await fs.readFile(file), contentType });
  };
}

// a mouse press where the button is, once the dialog has stopped moving
const press = async (page, loc) => {
  await page.waitForFunction(() => !document.getAnimations().some((a) => a.playState === "running" && a.effect?.target?.closest?.("#modal")));
  const b = await loc.boundingBox();
  await page.mouse.click(b.x + b.width / 2, b.y + b.height / 2);
};
const scrolls = (page) => page.evaluate(() => [...document.querySelectorAll("*")].filter((e) => e.scrollTop && !e.closest("#modal")).map((e) => (e.id || e.className) + ":" + e.scrollTop).concat("doc:" + document.scrollingElement.scrollTop).join(" "));
// what the test waits for, on what the page sent (a press taken is an
// earlier step of the ask than the request the fake answers)
const until = async (reached) => { for (let i = 0; i < 100 && !reached(); i++) await new Promise((r) => setTimeout(r, 100)); assert(reached(), "the page never sent what was waited for"); };
// the sheet's Translate control, once a translation has come back or failed
const settled = (page) => page.waitForFunction(() => document.querySelector("#modal .lib-tr") && !document.querySelector("#modal .lib-tr").disabled);
// every control of the sheet's bar, inside the window
const barFits = (page, width, height) => page.evaluate(([width, height]) => {
  const root = document.querySelector("#modal .lib-skillfile");
  if (!root) return ["no sheet"];
  const r = root.getBoundingClientRect();
  const past = [...root.querySelectorAll("button, input, textarea")].filter((e) => {
    const s = getComputedStyle(e), b = e.getBoundingClientRect();
    return s.display !== "none" && b.width > 0 && (b.left < r.left - 1 || b.right > r.right + 1 || b.left < 0 || b.right > width || b.top < 0 || b.bottom > height);
  }).map((e) => { const b = e.getBoundingClientRect(); return [e.textContent.trim() || e.className, b.left, b.right, b.top, b.bottom]; });
  if (past.length) throw new Error(`a control runs past the sheet: ${JSON.stringify({ root: [r.left, r.right, r.top, r.bottom], inner: [width, height], boxes: past })}`);  return past.concat(root.scrollWidth - root.clientWidth > 1 ? ["the sheet scrolls sideways"] : []);
}, [width, height]);

async function openSheet(browser, lang, seen, files, size = { width: 1440, height: 900 }) {
  const ctx = await browser.newContext({ viewport: size, reducedMotion: "reduce" });
  await ctx.addInitScript(() => { try { localStorage.setItem("magpie.libTab", "skills"); } catch {} });
  const page = await ctx.newPage();
  page.setDefaultTimeout(5000);
  page.setDefaultNavigationTimeout(60000);
  const errors = [], failed = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("requestfailed", (r) => failed.push(r.url()));
  await page.route("**/*", server(lang, seen, files));
  await page.goto("http://magpie.test/");
  await page.locator('button[data-view="library"]').click();
  await page.getByRole("button", { name: "A→Z", exact: true }).click();
  const row = page.locator("#view-library .lib-skill", { has: page.locator(".name", { hasText: /^writer/ }) });
  await row.waitFor();
  const before = await scrolls(page);
  await press(page, row.locator(".who"));
  const modal = page.locator("#modal .lib-skillfile");
  await modal.locator(".lib-mdview").waitFor();
  await page.waitForFunction(() => !document.getAnimations().some((a) => a.playState === "running" && a.effect?.target?.closest?.("#modal")));
  assert.equal(await scrolls(page), before, "opening the skill moved the page");
  return { ctx, page, modal, errors, failed, before };
}

const langs = ["zh", "zh-TW", "ja", "de", "ko"];
const shots = process.env.ARTIFACT_DIR;

for (const engine of (process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"])) {
  test(`${engine}: a skill's file is shown translated, and the file stays what is edited and saved`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    // a desk's width between too: there the dialog is 661px wide, where a
    // long language's buttons don't fit the bar in one line
    for (const size of [{ width: 1440, height: 900, name: "wide" }, { width: 1180, height: 800, name: "mid" }, { width: 420, height: 700, name: "small" }]) {
      for (const lang of [...langs, "en"]) {
        await t.test(`${lang} at ${size.width} by ${size.height}px`, async (subtest) => {
          const w = { translate: tr(lang, "Translate"), translating: tr(lang, "Translating…"), original: tr(lang, "Original"), edit: tr(lang, "Edit"), cancel: tr(lang, "Cancel"), save: tr(lang, "Save"), close: tr(lang, "Close") };
          const seen = { asks: [], posts: [], saves: [], mode: "ok" };
          let release;
          seen.gate = new Promise((r) => { release = r; });
          const { ctx, page, modal, errors, failed, before } = await openSheet(browser, lang, seen, { "SKILL.md": SKILL }, size);
          subtest.after(() => {
            if (errors.length) console.log(`${engine} ${lang} ${size.name}: page errors`, errors);
            ctx.close();
          });
          const view = modal.locator(".lib-skillbody .lib-mdview");
          const line = modal.locator(".lib-tr-line");
          const trBtn = modal.locator(".bar button.lib-tr");

          if (lang === "en") {
            // English: nothing to translate into, nothing offered
            assert.equal(await trBtn.isVisible(), false, "English is offered a translation");
            assert.equal(await line.isVisible(), false);
            assert.equal(seen.asks.length, 0);
            return;
          }
          // offered with the saved file, as written until the press
          assert.equal(await trBtn.textContent(), w.translate);
          assert.equal(await line.isVisible(), false);
          assert.equal((await view.locator(":is(h1,h2,h3,h4,h5,h6)").first().textContent()).trim(), "Writer");

          // the press sends the skill, the file and the language, never the text
          await press(page, trBtn);
          await until(() => seen.asks.length === 1);
          assert.deepEqual(seen.asks, [{ name: "writer", file: "SKILL.md", lang }]);
          assert.equal(JSON.stringify(seen.asks[0]).includes("release notes"), false, "the file's text was sent");
          // while it's on its way: said so, nothing else asked, the file as written
          assert.equal(await trBtn.textContent(), w.translating);
          assert.equal(await trBtn.isDisabled(), true);
          assert.equal(await line.isVisible(), false);
          assert.equal((await view.locator(":is(h1,h2,h3,h4,h5,h6)").first().textContent()).trim(), "Writer");
          assert.equal(await scrolls(page), before, "pressing Translate moved the page");
          assert.deepEqual(await barFits(page, size.width, size.height), []);
          if (shots) await page.screenshot({ path: path.join(shots, `skill-translate-waiting-${engine}-${lang}-${size.name}.png`) });

          // the translation: drawn as Markdown, under a line that says so
          release();
          await until(() => seen.asks.length === 1);
          await settled(page);
          assert.equal((await view.locator(":is(h1,h2,h3,h4,h5,h6)").first().textContent()).trim(), "Writer（译）");
          assert.equal((await view.locator("h4").first().textContent()).trim(), "Steps（译）");
          assert.equal((await view.locator("pre code").textContent()).trim(), "git log -1");
          assert.equal(await view.locator("a").getAttribute("href"), "https://example.com/guide");
          assert.deepEqual(await view.locator(".lib-fm dt").allTextContents(), ["name", "description"]);
          assert.equal(await line.isVisible(), true);
          assert.notEqual(await line.getAttribute("data-translated"), null, "the line doesn't say a model translated it");
          assert.equal(await line.textContent(), saidIn(lang));
          assert.equal(await trBtn.textContent(), w.original);
          assert.equal(await trBtn.isDisabled(), false);
          assert.deepEqual(await barFits(page, size.width, size.height), []);
          assert.equal(await scrolls(page), before, "showing the translation moved the page");
          assert.equal(seen.asks.length, 1);
          if (shots) await page.screenshot({ path: path.join(shots, `skill-translate-view-${engine}-${lang}-${size.name}.png`) });

          // Original brings the file back, and nothing is asked for it
          await press(page, trBtn);
          await page.waitForFunction(() => document.querySelector("#modal .lib-mdview :is(h1,h2,h3,h4,h5,h6)")?.textContent.trim() === "Writer");
          assert.equal(await line.isVisible(), false);
          assert.equal(await trBtn.textContent(), w.translate);
          assert.equal(seen.asks.length, 1);
          // a second press shows the translation again without asking again
          await press(page, trBtn);
          await page.waitForFunction(() => document.querySelector("#modal .lib-mdview :is(h1,h2,h3,h4,h5,h6)")?.textContent.trim() === "Writer（译）");
          assert.equal(await line.textContent(), saidIn(lang));
          assert.equal(seen.asks.length, 1, "a second press on the same file asked the model again");

          // Edit works on the file as written: the translation is left out of it
          await press(page, modal.locator(".bar button", { hasText: w.edit }));
          const ta = modal.locator("textarea.lib-skilltext");
          await ta.waitFor();
          assert.equal(await ta.inputValue(), SKILL);
          assert.equal(await trBtn.isVisible(), false, "Translate is offered while editing");
          assert.equal(await line.count() > 0 && await line.isVisible(), false);
          await ta.fill(SKILL + "\nKeep it brief.\n");
          await ta.press("ControlOrMeta+s");
          await modal.locator(".lib-mdview").waitFor();
          await page.waitForFunction(() => !document.querySelector("#modal .lib-tr")?.disabled);
          // what Save sent is the text box and what it was opened with
          assert.deepEqual(seen.saves, [{ name: "writer", file: "SKILL.md", text: SKILL + "\nKeep it brief.\n", was: SKILL }]);
          assert.equal(seen.asks.length, 1, "saving asked for a translation");
          // the sheet shows the saved file as written again
          assert.equal(await line.isVisible(), false);
          assert.equal(await modal.locator(".lib-mdview :is(h1,h2,h3,h4,h5,h6)").first().textContent(), "Writer");
          assert.equal(await trBtn.textContent(), w.translate);
          assert.equal(await scrolls(page), before, "a click moved the page");
          const border = await page.evaluate(() => [...document.querySelectorAll("#modal .lib-skillfile, #modal .lib-skillfile *")].filter((e) => parseFloat(getComputedStyle(e).borderLeftWidth) > 1 || getComputedStyle(e).backgroundImage.includes("gradient")).length);
          assert.equal(border, 0, "a left-border stripe or a gradient");
          assert.deepEqual(errors, []);
        });
      }
    }
  });

  test(`${engine}: a translation on its way is abandoned with the sheet or the file`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());

    // the sheet closes under the translation: the ask is stopped
    {
      const seen = { asks: [], posts: [], saves: [], mode: "ok" };
      let release;
      seen.gate = new Promise((r) => { release = r; });
      const { ctx, page, modal, errors, failed } = await openSheet(browser, "zh", seen, { "SKILL.md": SKILL });
      t.after(() => ctx.close());
      await press(page, modal.locator(".bar button.lib-tr"));
      await until(() => seen.asks.length === 1);
      assert.equal(await modal.locator(".bar button.lib-tr").isDisabled(), true);
      await press(page, modal.locator(".bar button", { hasText: tr("zh", "Close") }));
      await page.waitForFunction(() => !document.querySelector("#modal .lib-skillfile"));
      // let the page see the sheet gone and stop the request
      for (let i = 0; i < 20 && !failed.length; i++) await new Promise((r) => setTimeout(r, 100));
      release();
      assert.equal(failed.filter((u) => u.includes("/api/library/skills/translate")).length, 1,
        `the translation's request wasn't stopped when the sheet closed: ${JSON.stringify(failed)}`);
      await new Promise((r) => setTimeout(r, 300));
      assert.deepEqual(errors, []);
      // opened again: the file as written, nothing translated and nothing asked
      const reopened = { asks: seen.asks, posts: seen.posts, saves: [], mode: "ok" };
      const next = await openSheet(browser, "zh", reopened, { "SKILL.md": SKILL });
      t.after(() => next.ctx.close());
      assert.equal((await next.modal.locator(".lib-mdview :is(h1,h2,h3,h4,h5,h6)").first().textContent()).trim(), "Writer");
      assert.equal(await next.modal.locator(".lib-tr-line").isVisible(), false);
      assert.equal(await next.modal.locator(".bar button.lib-tr").textContent(), tr("zh", "Translate"));
      assert.equal(reopened.asks.length, 1);
    }

    // another file is shown under the translation: the late reply isn't shown
    {
      const seen = { asks: [], posts: [], saves: [], mode: "ok" };
      let release;
      seen.gate = new Promise((r) => { release = r; });
      const { ctx, page, modal, errors, failed } = await openSheet(browser, "zh", seen, { "SKILL.md": SKILL, "refs/notes.md": NOTES, "scripts/run.sh": "echo hi\n" });
      t.after(() => ctx.close());
      await press(page, modal.locator(".bar button.lib-tr"));
      await until(() => seen.asks.length === 1);
      assert.equal(await modal.locator(".bar button.lib-tr").isDisabled(), true);
      await press(page, modal.locator(".lib-filepick"));
      const menu = page.locator(".proto-menu");
      await menu.waitFor();
      await press(page, menu.locator(".pm-item", { hasText: "scripts/run.sh" }));
      await modal.locator("pre.lib-md", { hasText: "echo hi" }).waitFor();
      // the page stops the request, once
      for (let i = 0; i < 20 && !failed.some((u) => u.includes("/api/library/skills/translate")); i++) await new Promise((r) => setTimeout(r, 100));
      assert.equal(failed.filter((u) => u.includes("/api/library/skills/translate")).length, 1,
        `the translation's request wasn't stopped when another file was shown: ${JSON.stringify(failed)}`);
      release();
      await new Promise((r) => setTimeout(r, 400));
      assert.equal(await modal.locator(".lib-tr-line").isVisible(), false, "the other file is shown translated");
      assert.equal(await modal.locator(".bar button.lib-tr").isVisible(), false, "a file that isn't Markdown is offered a translation");
      assert.deepEqual(errors, []);
      // a Markdown file of the skill: offered, and asked for by its name
      seen.gate = null;
      await press(page, modal.locator(".lib-filepick"));
      await menu.waitFor();
      await press(page, menu.locator(".pm-item", { hasText: "refs/notes.md" }));
      await modal.locator(".lib-mdview :is(h1,h2,h3,h4,h5,h6)", { hasText: "Notes" }).waitFor();
      await press(page, modal.locator(".bar button.lib-tr"));
      await page.waitForFunction(() => document.querySelector("#modal .lib-mdview :is(h1,h2,h3,h4,h5,h6)")?.textContent.trim() === "Notes（译）");
      assert.deepEqual(seen.asks, [{ name: "writer", file: "SKILL.md", lang: "zh" }, { name: "writer", file: "refs/notes.md", lang: "zh" }]);
      assert.equal(await modal.locator(".lib-tr-line").textContent(), saidIn("zh"));
    }
  });

  test(`${engine}: a note typed hides Translate until it is saved, and a translation shown stays whatever the note holds`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const seen = { asks: [], posts: [], saves: [], mode: "ok" };
    const { ctx, page, modal, errors } = await openSheet(browser, "zh", seen, { "SKILL.md": SKILL }, { width: 1180, height: 800 });
    t.after(() => ctx.close());
    const trBtn = modal.locator(".bar button.lib-tr");
    const note = modal.locator(".lib-notein");
    const save = modal.locator(".bar button.primary");
    const view = modal.locator(".lib-skillbody .lib-mdview");
    const heading = () => view.locator(":is(h1,h2,h3,h4,h5,h6)").first().textContent().then((x) => x.trim());

    // typed, not saved: Translate is hidden and Save is shown
    assert.equal(await trBtn.isVisible(), true);
    await note.fill("For the weekly report");
    assert.equal(await trBtn.isVisible(), false, "Translate is offered over a note not saved");
    assert.equal(await save.isVisible(), true);
    assert.equal(seen.asks.length, 0);
    // saved: Translate again
    await press(page, save);
    await page.waitForFunction(() => { const b = document.querySelector("#modal .lib-skillfile .bar"); return b && b.querySelector("button.lib-tr") && !b.hidden && !b.querySelector("button.primary:not([hidden])"); });
    assert.equal(await save.isVisible(), false);

    // a translation shown, then a note typed: the control stays, reading Original
    await press(page, trBtn);
    await page.waitForFunction(() => document.querySelector("#modal .lib-mdview :is(h1,h2,h3,h4,h5,h6)")?.textContent.trim() === "Writer（译）");
    assert.equal(await trBtn.textContent(), tr("zh", "Original"));
    await note.fill("Typed after the translation");
    assert.equal(await trBtn.textContent(), tr("zh", "Original"), "a typed note took the translation's control away");
    assert.equal(await save.isVisible(), true);
    // Original: the file as written, the typed note and Save left as they are
    await press(page, trBtn);
    await page.waitForFunction(() => document.querySelector("#modal .lib-mdview :is(h1,h2,h3,h4,h5,h6)")?.textContent.trim() === "Writer");
    assert.equal(await modal.locator(".lib-tr-line").isVisible(), false);
    assert.equal(await note.inputValue(), "Typed after the translation");
    assert.equal(await save.isVisible(), true);
    assert.equal(await trBtn.textContent(), tr("zh", "Translate"));
    assert.equal(seen.asks.length, 1, "a note typed asked for a translation");
    assert.deepEqual(errors, []);
  });

  test(`${engine}: the path in the bar leaves room for Translate, Edit and Close`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const LONG = `${HOME}/.magpie/library/skills/longpath-skill-with-a-folder-name-made-long-for-this-measure`;
    // the bar's controls on one line: none under the Remove button, the
    // text buttons on one line, the path centred with them
    const oneLine = async (page, said) => {
      const m = await page.evaluate(() => {
        const bar = document.querySelector("#modal .lib-skillfile .bar");
        const shown = [...bar.children].filter((e) => !e.hidden && getComputedStyle(e).display !== "none").map((e) => e.getBoundingClientRect());
        const rm = bar.querySelector(".lib-skillrm").getBoundingClientRect();
        const tops = [...bar.querySelectorAll(":scope > .text")].filter((e) => !e.hidden).map((e) => e.getBoundingClientRect().top);
        const path = bar.querySelector(".lib-pathhold .lib-path").getBoundingClientRect();
        return { under: shown.filter((b) => b.top >= rm.bottom - 1).length, tops: Math.max(...tops) - Math.min(...tops), centre: Math.abs(path.top + path.height / 2 - (rm.top + rm.height / 2)) };
      });
      assert.equal(m.under, 0, `${said}: a control sits under the Remove button`);
      assert(m.tops <= 1, `${said}: the text buttons' tops are ${m.tops}px apart`);
      // the path's button is 22px high beside 28px ones: its middle sits a pixel over theirs
      assert(m.centre <= 2, `${said}: the path is ${m.centre}px off the Remove button's middle`);
    };
    // the path's button fills its holder and its text is cut with an ellipsis
    const cutPath = async (page, said) => {
      const c = await page.evaluate(() => {
        const holder = document.querySelector("#modal .lib-skillfile .bar .lib-pathhold"), p = holder.querySelector(".lib-path");
        const range = document.createRange(); range.selectNodeContents(p);
        return { text: range.getBoundingClientRect().width, box: p.getBoundingClientRect().width, holder: holder.getBoundingClientRect().width, overflow: getComputedStyle(p).textOverflow };
      });
      assert(c.text > c.box + 1, `${said}: the path's text (${c.text}px) isn't cut in its box (${c.box}px)`);
      assert.equal(c.overflow, "ellipsis", `${said}: the path's text-overflow`);
      assert(Math.abs(c.box - c.holder) <= 1, `${said}: the path's button is ${c.box}px wide in a holder of ${c.holder}px`);
    };
    const edit = (lang) => new RegExp(`^${tr(lang, "Edit")}$`);

    // a long path at a desk's width: one line in every state, and Edit opens the text box
    for (const lang of langs) {
      const seen = { asks: [], posts: [], saves: [], mode: "ok", path: LONG };
      let release;
      seen.gate = new Promise((r) => { release = r; });
      const { ctx, page, modal, errors } = await openSheet(browser, lang, seen, { "SKILL.md": SKILL }, { width: 1100, height: 800 });
      t.after(() => ctx.close());
      const trBtn = modal.locator(".bar button.lib-tr");
      await oneLine(page, `${lang} before`);
      await cutPath(page, `${lang} before`);
      assert.deepEqual(await barFits(page, 1100, 800), []);
      await press(page, trBtn);
      await page.waitForFunction(() => document.querySelector("#modal .lib-tr")?.disabled);
      await oneLine(page, `${lang} translating`);
      await modal.locator(".lib-notein").fill("Typed while it translates");
      await oneLine(page, `${lang} translating, Save shown`);
      release();
      await settled(page);
      await oneLine(page, `${lang} after`);
      assert.equal(await trBtn.textContent(), tr(lang, "Original"));
      await modal.locator(".lib-notein").fill("Typed after it came back");
      await oneLine(page, `${lang} after, Save shown`);
      assert.deepEqual(await barFits(page, 1100, 800), []);
      await press(page, modal.locator(".bar button", { hasText: edit(lang) }));
      await modal.locator("textarea.lib-skilltext").waitFor();
      assert.deepEqual(errors, []);
    }

    // German, the test's path: one line through every state at 1100px, and
    // at 700px before, while translating and after
    for (const [width, states] of [[1100, ["before", "translating", "translatingSave", "after", "afterSave"]], [700, ["before", "translating", "after"]]]) {
      const seen = { asks: [], posts: [], saves: [], mode: "ok" };
      let release;
      seen.gate = new Promise((r) => { release = r; });
      const { ctx, page, modal, errors } = await openSheet(browser, "de", seen, { "SKILL.md": SKILL }, { width, height: 800 });
      t.after(() => ctx.close());
      const trBtn = modal.locator(".bar button.lib-tr");
      if (states.includes("before")) await oneLine(page, `de ${width} before`);
      await press(page, trBtn);
      await page.waitForFunction(() => document.querySelector("#modal .lib-tr")?.disabled);
      assert.equal(await trBtn.textContent(), tr("de", "Translating…"));
      if (states.includes("translating")) await oneLine(page, `de ${width} translating`);
      await modal.locator(".lib-notein").fill("Getippt, während übersetzt wird");
      if (states.includes("translatingSave")) await oneLine(page, `de ${width} translating, Save shown`);
      release();
      await settled(page);
      if (states.includes("after")) await oneLine(page, `de ${width} after`);
      if (states.includes("afterSave")) await oneLine(page, `de ${width} after, Save shown`);
      assert.deepEqual(await barFits(page, width, 800), []);
      assert.deepEqual(errors, []);
    }
  });

  test(`${engine}: a failed translation leaves the file, and the question is asked first`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());

    // the route fails: the file as written, under a line that says so
    {
      const seen = { asks: [], posts: [], saves: [], mode: "fail" };
      const { ctx, page, modal, errors } = await openSheet(browser, "ja", seen, { "SKILL.md": SKILL }, { width: 420, height: 700 });
      t.after(() => ctx.close());
      const line = modal.locator(".lib-tr-line");
      await press(page, modal.locator(".bar button.lib-tr"));
      await page.waitForFunction(() => document.querySelector("#modal .lib-tr-line") && !document.querySelector("#modal .lib-tr-line").hidden);
      assert.equal((await modal.locator(".lib-mdview :is(h1,h2,h3,h4,h5,h6)").first().textContent()).trim(), "Writer");
      assert.equal(await line.textContent(), tr("ja", "This file could not be translated."));
      assert.equal(await line.getAttribute("data-translated"), null);
      assert.equal(await line.evaluate((e) => e.classList.contains("err")), true, "the line isn't marked as an error");
      assert.equal(await modal.locator(".bar button.lib-tr").isDisabled(), false);
      assert.equal(await modal.locator(".bar button.lib-tr").textContent(), tr("ja", "Translate"));
      assert.deepEqual(await barFits(page, 420, 700), []);
      assert.deepEqual(errors, []);
      // asked again on the next press, and shown once it comes
      seen.mode = "ok";
      await press(page, modal.locator(".bar button.lib-tr"));
      await page.waitForFunction(() => document.querySelector("#modal .lib-mdview :is(h1,h2,h3,h4,h5,h6)")?.textContent.trim() === "Writer（译）");
      assert.equal(await line.textContent(), saidIn("ja"));
      assert.equal(seen.asks.length, 2);
    }

    // nothing answered in Settings: the question the listings show, and
    // nothing sent for the file until it is
    {
      const seen = { asks: [], posts: [], saves: [], mode: "ask", settings: { translate: "", translateOK: false } };
      const { ctx, page, modal, errors } = await openSheet(browser, "de", seen, { "SKILL.md": SKILL }, { width: 420, height: 700 });
      t.after(() => ctx.close());
      const line = modal.locator(".lib-tr-line");
      const ask = modal.locator(".tr-ask");
      assert.equal(await ask.count(), 1, "the sheet has no line for the question");
      assert.equal(await ask.isVisible(), false);
      await press(page, modal.locator(".bar button.lib-tr"));
      await ask.waitFor();
      assert.equal(await ask.locator(".tr-ask-q").textContent(), askIn("de"));
      assert.deepEqual(seen.asks, [{ name: "writer", file: "SKILL.md", lang: "de" }]);
      assert.equal(await modal.locator(".lib-tr-line").isVisible(), false, "a failed translation is said of a question");
      assert.equal((await modal.locator(".lib-mdview :is(h1,h2,h3,h4,h5,h6)").first().textContent()).trim(), "Writer");
      assert.equal(await modal.locator(".bar button.lib-tr").textContent(), tr("de", "Translate"));
      assert.deepEqual(await barFits(page, 420, 700), []);
      if (shots) await page.screenshot({ path: path.join(shots, `skill-translate-ask-${engine}-de-small.png`) });
      // Translate: the yes is saved as the listings save it, and the file
      // is asked for again
      await press(page, ask.getByRole("button", { name: tr("de", "Translate"), exact: true }));
      await page.waitForFunction(() => document.querySelector("#modal .lib-mdview :is(h1,h2,h3,h4,h5,h6)")?.textContent.trim() === "Writer（译）");
      assert.equal(seen.posts.some((p) => p.translateOK === true), true, `the yes wasn't saved: ${JSON.stringify(seen.posts)}`);
      assert.equal(seen.asks.length, 2);
      assert.equal(await ask.isVisible(), false);
      assert.equal(await modal.locator(".lib-tr-line").textContent(), saidIn("de"));
      assert.equal(await modal.locator(".bar button.lib-tr").textContent(), tr("de", "Original"));
      assert.deepEqual(errors, []);
    }

    // Keep as written: translation off, and nothing offered after it
    {
      const seen = { asks: [], posts: [], saves: [], mode: "ask", settings: { translate: "", translateOK: false } };
      const { ctx, page, modal, errors } = await openSheet(browser, "zh", seen, { "SKILL.md": SKILL });
      t.after(() => ctx.close());
      const ask = modal.locator(".tr-ask");
      await press(page, modal.locator(".bar button.lib-tr"));
      await ask.waitFor();
      await press(page, ask.getByRole("button", { name: tr("zh", "Keep as written"), exact: true }));
      await page.waitForFunction(() => document.querySelector("#modal .bar button.lib-tr")?.hidden);
      assert.equal(seen.posts.some((p) => p.translate === "off"), true, `off wasn't saved: ${JSON.stringify(seen.posts)}`);
      assert.equal((await modal.locator(".lib-mdview :is(h1,h2,h3,h4,h5,h6)").first().textContent()).trim(), "Writer");
      assert.equal(seen.asks.length, 1);
      assert.deepEqual(errors, []);
    }

    // translation off in Settings: no Translate to press
    {
      const seen = { asks: [], posts: [], saves: [], mode: "ok", settings: { translate: "off" } };
      const { ctx, page, modal } = await openSheet(browser, "zh", seen, { "SKILL.md": SKILL });
      t.after(() => ctx.close());
      assert.equal(await modal.locator(".bar button.lib-tr").isVisible(), false);
      assert.equal(seen.asks.length, 0);
    }
  });

  test(`${engine}: a sheet that was closed, or is being edited, asks for nothing once the question is answered`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    // the answer reaches the page as a pick in Settings does (translatemodel.js)
    const answer = (page) => page.evaluate(() => window.translateAgain());
    // what the page sends for the file after the answer, or nothing
    const sentAfter = async (seen) => { for (let i = 0; i < 30 && seen.asks.length < 2; i++) await new Promise((r) => setTimeout(r, 100)); return seen.asks.length - 1; };
    const ask = { asks: [], posts: [], saves: [], mode: "ask", settings: { translate: "", translateOK: false } };

    // closed while the question stood: nothing is sent for a sheet nobody is looking at
    {
      const seen = { ...ask, asks: [], posts: [], saves: [] };
      const { ctx, page, modal, errors } = await openSheet(browser, "zh", seen, { "SKILL.md": SKILL });
      t.after(() => ctx.close());
      await press(page, modal.locator(".bar button.lib-tr"));
      await modal.locator(".tr-ask").waitFor();
      assert.equal(seen.asks.length, 1);
      assert.equal(await modal.locator(".tr-ask-q").textContent(), askIn("zh"));
      await press(page, modal.locator(".bar button", { hasText: tr("zh", "Close") }));
      await page.waitForFunction(() => !document.querySelector("#modal .lib-skillfile"));
      seen.mode = "ok";
      await answer(page);
      assert.equal(await sentAfter(seen), 0, "a translation was asked for after the sheet closed");
      assert.equal(await page.locator("#modal .lib-skillfile").count(), 0, "the sheet was opened again");
      assert.deepEqual(errors, []);
    }

    // its text box open when the answer comes: the box and what was typed stay
    {
      const seen = { ...ask, asks: [], posts: [], saves: [] };
      const { ctx, page, modal, errors } = await openSheet(browser, "zh", seen, { "SKILL.md": SKILL });
      t.after(() => ctx.close());
      await press(page, modal.locator(".bar button.lib-tr"));
      await modal.locator(".tr-ask").waitFor();
      await press(page, modal.locator(".bar button", { hasText: tr("zh", "Edit") }));
      const box = modal.locator("textarea.lib-skilltext");
      await box.waitFor();
      const typed = SKILL + "\nTyped, not saved yet.\n";
      await box.fill(typed);
      seen.mode = "ok";
      await answer(page);
      assert.equal(await sentAfter(seen), 0, "a translation was asked for over the open text box");
      assert.equal(await box.count(), 1, "the text box was replaced");
      assert.equal(await box.inputValue(), typed);
      assert.deepEqual(errors, []);
    }
  });

  test(`${engine}: a file with nothing to translate, and no model to translate with, say so`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const whereIn = (key) => tr("zh", key).replace("{where}", ["Settings", "Models", "Advanced", "Translation"].map((k) => tr("zh", k)).join(" › "));
    const plain = async (line, said) => {
      // the line in the ordinary style: the words given, and no error style
      assert.equal(await line.textContent(), said);
      assert.equal(await line.evaluate((e) => e.classList.contains("err")), false, "the line has the error style");
      assert.equal(await line.getAttribute("data-translated"), null);
    };

    // a file whose Markdown holds a code block only: nothing failed, and
    // the model is asked nothing, by the first press or a second
    {
      const code = "```sh\necho hi\n```\n";
      const seen = { asks: [], posts: [], saves: [], mode: "same" };
      const { ctx, page, modal, errors } = await openSheet(browser, "zh", seen, { "SKILL.md": code }, { width: 420, height: 700 });
      t.after(() => ctx.close());
      const line = modal.locator(".lib-tr-line"), trBtn = modal.locator(".bar button.lib-tr");
      await press(page, trBtn);
      await page.waitForFunction(() => document.querySelector("#modal .lib-tr-line") && !document.querySelector("#modal .lib-tr-line").hidden);
      await plain(line, tr("zh", "Nothing in this file needs translating."));
      assert.equal((await modal.locator(".lib-mdview pre code").textContent()).trim(), "echo hi");
      assert.equal((await modal.locator(".lib-mdview :is(h1,h2,h3,h4,h5,h6)").count()), 0);
      assert.equal(await trBtn.isDisabled(), false);
      assert.equal(await trBtn.textContent(), tr("zh", "Translate"));
      assert.equal(seen.asks.length, 1);
      assert.equal(seen.model || 0, 0, "the model was asked for a file with nothing to translate");
      assert.deepEqual(await barFits(page, 420, 700), []);
      await press(page, trBtn);
      await page.waitForFunction(() => document.querySelector("#modal .lib-tr-line") && !document.querySelector("#modal .lib-tr-line").hidden);
      await plain(line, tr("zh", "Nothing in this file needs translating."));
      assert.equal(seen.asks.length, 2);
      assert.equal(seen.model || 0, 0, "the model was asked by the second press");
      assert.equal(await trBtn.textContent(), tr("zh", "Translate"));
      assert.deepEqual(errors, []);
    }

    // no model is set for translation: said so, the file as written, and
    // Translate stays offered, so that a model picked since is used
    {
      const seen = { asks: [], posts: [], saves: [], mode: "nomodel" };
      const { ctx, page, modal, errors } = await openSheet(browser, "zh", seen, { "SKILL.md": SKILL }, { width: 420, height: 700 });
      t.after(() => ctx.close());
      const line = modal.locator(".lib-tr-line"), trBtn = modal.locator(".bar button.lib-tr");
      await press(page, trBtn);
      await page.waitForFunction(() => document.querySelector("#modal .lib-tr-line") && !document.querySelector("#modal .lib-tr-line").hidden);
      await plain(line, whereIn("No model is set for translation. Pick one in {where}."));
      assert.equal((await modal.locator(".lib-mdview :is(h1,h2,h3,h4,h5,h6)").first().textContent()).trim(), "Writer");
      assert.equal(await trBtn.isDisabled(), false);
      assert.equal(await trBtn.textContent(), tr("zh", "Translate"));
      assert.equal(seen.model || 0, 0);
      assert.deepEqual(await barFits(page, 420, 700), []);
      seen.mode = "ok";
      await press(page, trBtn);
      await settled(page);
      await page.waitForFunction(() => document.querySelector("#modal .lib-mdview :is(h1,h2,h3,h4,h5,h6)")?.textContent.trim() === "Writer（译）");
      assert.equal(await line.textContent(), saidIn("zh"));
      assert.notEqual(await line.getAttribute("data-translated"), null);
      assert.equal(seen.model, 1);
      assert.equal(seen.asks.length, 2);
      assert.deepEqual(errors, []);
    }
  });
}
