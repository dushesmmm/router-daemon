// Снимает сцены для анимаций README: настоящая страница админки с выдуманными данными и чат с ботом.
//   node docs/demo/record.mjs <папка> && python docs/demo/render.py <папка>
// Здесь только неподвижные снимки и координаты, движение (курсор, прокрутку, переходы) рисует render.py.
// Нужны Node 22+, Chrome (путь можно задать в CHROME) и Python с Pillow. Роутер не нужен.
import http from "node:http";
import { spawn } from "node:child_process";
import { mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

const out = resolve(process.argv[2] || join(tmpdir(), "ztune-demo"));
mkdirSync(out, { recursive: true });
const here = import.meta.dirname;
const index = readFileSync(join(here, "../../internal/admin/index.html"));
const chat = readFileSync(join(here, "bot.html"));
const sleep = ms => new Promise(r => setTimeout(r, ms));

// выдуманные данные: адреса из диапазонов для документации
const ago = min => new Date(Date.now() - min * 60000).toISOString();
const cats = ["youtube", "discord", "pinterest", "instagram", "whatsapp", "steam"];
const S = {
  a: "--payload=tls_client_hello --lua-desync=multisplit:pos=1:seqovl=681:seqovl_pattern=tls_google",
  b: "--payload=tls_client_hello --lua-desync=fakeddisorder:pos=midsld:tcp_md5",
  c: "--payload=tls_client_hello --lua-desync=multisplit:pos=1:seqovl=568:seqovl_pattern=tls_4pda",
  d: "--payload=tls_client_hello --lua-desync=fake:blob=tls_google:tcp_md5:repeats=6",
};
const row = (strategy, source, score, last, runs, min, active, fails = 0) => ({ strategy, source, score, last, runs, last_run: ago(min), fails, active });
const health = Object.fromEntries([...cats, "discord-voice", "quic"].map(c => [c, { ok: true, score: 1, checked: ago(1), fails_in_row: 0 }]));
const state = {
  version: "v1.4.0", uptime: "76h12m0s", busy: false, busy_what: "", tune_at: "04:00", watch_every: "2m0s", no_tcp_timestamps: true,
  categories: cats, health, fallback: {}, history: { youtube: [S.c], discord: [S.d] },
  active: { youtube: S.a, discord: S.b, pinterest: S.c, instagram: S.d, whatsapp: S.b, steam: S.b },
  board: Object.fromEntries(cats.map(c => [c, [
    row(S.a, "flowseal:general", 1, 1, 14, 300, c === "youtube"), row(S.b, "mutate", 0.98, 1, 9, 310, c !== "youtube"),
    row(S.c, "cross", 0.93, 0.9, 7, 320, false), row(S.d, "random", 0.81, 0.75, 5, 330, false, 1)]])),
  last_tune: ago(290), report: "youtube: без обхода 0.20, перепроверено 8, новых 36, хороших 11, лучшая 1.00 (активная 1.00)\ndiscord: без обхода 0.00, перепроверено 8, новых 36, хороших 9, лучшая 1.00 (активная 1.00)",
  voice: [{ addr: "203.0.113.40:50004", seen: ago(35) }, { addr: "203.0.113.41:50021", seen: ago(900) }],
  versions: {}, flowseal: { count: 146, updated: ago(290) }, upgrade: { available: false },
  vpn: { enabled: true, ok: true, ip: "203.0.113.10", colo: "HEL", rtt: "247ms", checked: ago(2), since: ago(4300) },
  system: { cpu: 7, mem_used: 104 << 20, mem_total: 234 << 20, procs: { nfqws2: true, "sing-box": true } },
  telegram: { Active: 6, CF: 214, Pooled: 171, WS: 0, Direct: 0, Passthrough: 3, Failed: 1 },
  events: [
    { time: ago(290), level: "info", msg: "youtube: без обхода 0.20, перепроверено 8, новых 36, хороших 11, лучшая 1.00 (активная 1.00)" },
    { time: ago(200), level: "info", msg: "через VPN добавлен сайт example.org (all)" },
    { time: ago(64), level: "warn", msg: "discord: упало (0.00, 2 раз подряд): dc-asset:tls dc-gw:tls" },
    { time: ago(63), level: "info", msg: "discord: новая стратегия (сторож), проверка 1.00" },
    { time: ago(40), level: "warn", msg: "боевой nfqws2 не был запущен, поднял" },
    { time: ago(12), level: "info", msg: "подмена адресов: i.ytimg.com, cdn.steamusercontent.com" }],
};
const sites = { vpn: true, vpn_wifi: ["Дом VPN"], lan_wifi: ["Дом"], sites: [{ domain: "example.org", scope: "all" }], bypass: [{ domain: "example.net", scope: "discord" }] };
const settings = { tune_at: "04:00", tune_budget: "1h15m0s", candidates: 36, tg_relay: true, no_tcp_timestamps: true, notify_chat: "", has_notify_token: true, has_admin_token: true, categories: cats };

const srv = http.createServer((q, r) => {
  const json = v => { r.setHeader("Content-Type", "application/json; charset=utf-8"); r.end(JSON.stringify(v)); };
  if (q.url === "/api/status") return json(state);
  if (q.url === "/api/settings") return json(settings);
  if (q.url === "/api/site-fix") { // тексты такие же, как в internal/sitefix/text.go
    let b = "";
    q.on("data", d => b += d).on("end", () => {
      const domain = new URL(JSON.parse(b).link).hostname.replace(/^www\./, ""), first = domain === "example.com";
      sites.bypass.push({ domain, scope: "discord" });
      setTimeout(() => json({ share: first ? "https://github.com/" : "", report: { domain, way: "bypass", near: first ? [{ domain: "img.example.net", url: "https://img.example.net/1.png" }, { domain: "cdn.example.org", url: "https://cdn.example.org/a.js" }] : [] },
        text: `${domain} открыл через обход, без VPN. Было так: провайдер рвал связь по имени сайта. Если он был открыт, обнови страницу, иногда нужно подождать минуту.` }), 1200);
    });
    return;
  }
  if (q.url === "/api/vpn-sites" && q.method === "POST") {
    let b = "";
    q.on("data", d => b += d).on("end", () => {
      const { link, scope } = JSON.parse(b), domain = link.replace(/^www\./, "");
      sites.bypass = sites.bypass.filter(x => x.domain !== domain);
      const old = sites.sites.find(x => x.domain === domain);
      if (old) old.scope = scope; else sites.sites.push({ domain, scope });
      json({ domain, code: 200 });
    });
    return;
  }
  if (q.method === "DELETE") {
    for (const k of ["sites", "bypass"]) sites[k] = sites[k].filter(x => "/api/vpn-sites/" + x.domain !== q.url);
    return json({ ok: "убрал" });
  }
  if (q.url === "/api/vpn-sites") return json(sites);
  if (q.url.startsWith("/api/list/")) return r.end("example.net\nexample.org\n");
  r.setHeader("Content-Type", "text/html; charset=utf-8");
  r.end(q.url === "/bot" ? chat : index);
});
await new Promise(r => srv.listen(0, "127.0.0.1", r));
const base = `http://127.0.0.1:${srv.address().port}`;

const profile = join(out, "chrome");
const chrome = spawn(process.env.CHROME || "C:/Program Files/Google/Chrome/Application/chrome.exe",
  ["--headless=new", "--remote-debugging-port=0", "--no-first-run", "--no-proxy-server", "--hide-scrollbars", `--user-data-dir=${profile}`, "about:blank"]);
const wsURL = await new Promise(r => { let b = ""; chrome.stderr.on("data", d => { b += d; const m = b.match(/ws:\/\/\S+/); if (m) r(m[0]); }); });
const port = new URL(wsURL).port;
const page = (await (await fetch(`http://127.0.0.1:${port}/json`)).json()).find(t => t.type === "page");
const ws = new WebSocket(page.webSocketDebuggerUrl);
await new Promise(r => ws.onopen = r);
let id = 0; const wait = new Map();
ws.onmessage = e => { const m = JSON.parse(e.data); if (wait.has(m.id)) { wait.get(m.id)(m); wait.delete(m.id); } };
const cdp = (method, params = {}) => new Promise((ok, no) => {
  wait.set(++id, m => m.error ? no(new Error(method + ": " + m.error.message)) : ok(m.result));
  ws.send(JSON.stringify({ id, method, params }));
});
const js = async x => {
  const r = await cdp("Runtime.evaluate", { expression: `(async()=>{${x}})()`, awaitPromise: true, returnByValue: true });
  if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text);
  return r.result.value;
};
const scenes = { admin: [], site: [] };
let shots = 0;
// сцена: снимок всей страницы, прокрутка, подпись, сколько держать и куда потом повести курсор и кликнуть
async function scene(kind, hold, caption, { scroll = 0, click = null, quick = false } = {}) {
  const file = `s${String(shots++).padStart(2, "0")}.png`;
  const r = await js(`
    scrollTo(0, 0);
    const box = s => { const b = document.querySelector(s).getBoundingClientRect(); return [b.left + Math.min(b.width / 2, 120), b.top + b.height / 2]; };
    const top = s => document.querySelector(s).getBoundingClientRect().top;
    return { h: Math.max(innerHeight, document.documentElement.scrollHeight), y: ${typeof scroll === "string" ? `top(${JSON.stringify(scroll)}) - 24` : scroll}, c: ${click ? `box(${JSON.stringify(click)})` : "null"} }`);
  const { width, height } = size;
  const png = await cdp("Page.captureScreenshot", { format: "png", captureBeyondViewport: true, clip: { x: 0, y: 0, width, height: r.h, scale: 1 } });
  writeFileSync(join(out, file), Buffer.from(png.data, "base64"));
  scenes[kind].push({ file, hold, caption, scroll: Math.round(Math.max(0, Math.min(r.y, r.h - height))), click: r.c, quick });
}
let size;
const view = async (width, height) => { size = { width, height }; await cdp("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: false }); };
const nav = p => `.nav a[data-p=${p}]`;

try {
  await cdp("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: "dark" }] });

  // вся админка
  await view(1200, 700);
  await cdp("Page.navigate", { url: base + "/#overview" });
  await sleep(1200);
  const go = async p => { await js(`location.hash = "#${p}"`); await sleep(450); };
  const poll = () => sleep(5300); // страница сама опрашивает /api/status раз в 5 секунд
  const open = async () => js(`document.activeElement.blur()`);
  await scene("admin", 2200, "Видно, что работает прямо сейчас");
  await scene("admin", 2200, "Каждый сервис проверяется раз в 2 минуты", { scroll: "#svcs" });
  health.discord = { ok: false, score: 0, checked: ago(0), fails_in_row: 2, detail: "dc-asset:tls dc-gw:tls" };
  await poll();
  await scene("admin", 2200, "Если что-то упало, роутер это заметит");
  health.discord = { ok: true, score: 1, checked: ago(0), fails_in_row: 0 };
  state.active.discord = S.c;
  await poll();
  await scene("admin", 1800, "И сам включит другую стратегию", { click: nav("rating") });
  await go("rating");
  await scene("admin", 2600, "Ночью он пробует новые и ведёт рейтинг", { click: nav("sites") });
  await go("sites");
  await scene("admin", 2400, "Не открывается сайт? Вставь ссылку, роутер найдёт путь", { click: nav("vpn") });
  await go("vpn");
  await scene("admin", 2400, "Через VPN - TikTok, WhatsApp и нейросети", { click: nav("telegram") });
  await go("telegram");
  await scene("admin", 2000, "Telegram работает без прокси в приложениях", { click: nav("lists") });
  await go("lists");
  await scene("admin", 1800, "Свои домены для обхода без VPN", { click: nav("settings") });
  await go("settings"); await sleep(300);
  await scene("admin", 1600, "Время подбора, уведомления, пароль");
  await scene("admin", 1800, "Сервисы, которые нужно обходить", { scroll: 9999 });
  await scene("admin", 300, "Сервисы, которые нужно обходить", { click: nav("log") });
  await go("log");
  await scene("admin", 2400, "В журнале видно, что роутер починил сам", { click: nav("overview") });
  state.upgrade = { available: true, latest: "v1.5.0", notes: "- Что нового в этой версии, простыми словами", url: "" };
  await go("overview"); await poll();
  await scene("admin", 2600, "Новая версия ставится одной кнопкой");

  // как добавить сайт: страница без верхнего блока, чтобы всё помещалось и ничего не прыгало
  state.upgrade = { available: false };
  sites.sites = []; sites.bypass = [];
  await view(960, 640);
  await cdp("Page.navigate", { url: base + "/?site#sites" });
  await sleep(1200);
  await js(`const st = document.createElement("style"); st.textContent = ".sys{display:none!important}#siteMsg{min-height:4.7em!important}#siteNear{min-height:150px}"; document.head.append(st)`);
  await scene("site", 1600, "Сайт не открывается? Вставь ссылку", { click: "#siteLink" });
  const link = "https://www.example.com/page";
  for (let n = 1; n <= link.length; n++) {
    await js(`const i = document.getElementById("siteLink"); i.focus(); i.value = ${JSON.stringify(link.slice(0, n))}`);
    await scene("site", n === link.length ? 700 : 45, "Вставь ссылку", { quick: true, click: n === link.length ? "#siteAdd" : null });
  }
  await js(`document.getElementById("siteAdd").click()`); await sleep(300); await open();
  await scene("site", 1500, "Роутер пробует обход, потом VPN");
  await sleep(1600);
  await scene("site", 3200, "Нашёл путь и включил сам", { click: "[data-near=all]" });
  await js(`document.querySelector("[data-near=all]").click()`); await sleep(300);
  await scene("site", 1200, "Картинки сайта лежат на других адресах - чинит и их");
  await sleep(3000); await open();
  await scene("site", 2600, "Картинки сайта лежат на других адресах - чинит и их", { click: "[data-site]" });
  await js(`const s = document.querySelector("[data-site]"); s.value = "vpn"; s.dispatchEvent(new Event("change", { bubbles: true }))`); await sleep(900);
  await scene("site", 2000, "Можно переключить на VPN и выбрать Wi-Fi", { click: "[data-del]" });
  await js(`document.querySelector("[data-del]").click()`); await sleep(700);
  await scene("site", 2000, "Или убрать сайт из списка");

  // бот: один снимок всей переписки и границы сообщений
  await view(480, 640);
  await cdp("Page.navigate", { url: base + "/bot" });
  await sleep(500);
  const bot = await js("return layout()");
  const png = await cdp("Page.captureScreenshot", { format: "png", captureBeyondViewport: true, clip: { x: 0, y: 0, width: 480, height: bot.height, scale: 1 } });
  writeFileSync(join(out, "bot.png"), Buffer.from(png.data, "base64"));

  writeFileSync(join(out, "scenes.json"), JSON.stringify({
    admin: { size: [1200, 700], scenes: scenes.admin }, site: { size: [960, 640], scenes: scenes.site }, bot: { size: [480, 640], ...bot } }, null, 1));
  console.log(`снимков: ${shots + 1}, папка ${out}`);
} finally {
  await cdp("Browser.close").catch(() => {});
  srv.close();
  await sleep(500);
  try { rmSync(profile, { recursive: true, force: true }); } catch { /* Chrome ещё держит файлы */ }
}
process.exit(0);
