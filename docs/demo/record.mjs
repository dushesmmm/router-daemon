// Снимает кадры для гифок README: настоящая страница админки с выдуманными данными и чат с ботом.
//   node docs/demo/record.mjs <папка для кадров> && python docs/demo/gif.py <папка для кадров>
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
const sites = { enabled: true, vpn_wifi: ["Дом VPN"], lan_wifi: ["Дом"], sites: [{ domain: "example.org", scope: "all" }] };
const settings = { tune_at: "04:00", tune_budget: "1h15m0s", candidates: 36, tg_relay: true, no_tcp_timestamps: true, notify_chat: "", has_notify_token: true, has_admin_token: true, categories: cats };

const srv = http.createServer((q, r) => {
  const json = v => { r.setHeader("Content-Type", "application/json; charset=utf-8"); r.end(JSON.stringify(v)); };
  if (q.url === "/api/status") return json(state);
  if (q.url === "/api/settings") return json(settings);
  if (q.url === "/api/vpn-sites" && q.method === "POST") {
    let b = "";
    q.on("data", d => b += d).on("end", () => {
      const { link, scope } = JSON.parse(b), domain = link.replace(/^www\./, "");
      sites.sites.push({ domain, scope });
      json({ domain, code: 200 });
    });
    return;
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
const frames = { admin: [], bot: [] };
async function shot(kind, ms, caption) {
  const file = `${kind}-${String(frames[kind].length).padStart(2, "0")}.png`;
  writeFileSync(join(out, file), Buffer.from((await cdp("Page.captureScreenshot", { format: "png" })).data, "base64"));
  frames[kind].push({ file, ms, caption });
}
const view = (width, height) => cdp("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: false });

try {
  await cdp("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: "dark" }] });

  // админка
  await view(1200, 720);
  await cdp("Page.navigate", { url: base + "/#overview" });
  await sleep(1200);
  const go = async (p, sel) => {
    await js(`location.hash="#${p}"; await new Promise(r=>setTimeout(r,350)); ${sel ? `scrollTo(0, document.querySelector(${JSON.stringify(sel)}).getBoundingClientRect().top + scrollY - 20)` : "scrollTo(0,0)"}`);
    await sleep(200);
  };
  const reload = () => js(`await load(); await new Promise(r=>setTimeout(r,100))`).catch(() => sleep(5300)); // load() спрятан в блоке: ждём опрос
  await shot("admin", 2600, "Обзор: видно, что работает прямо сейчас");
  await go("overview", "#svcs");
  await shot("admin", 2600, "Каждый сервис проверяется настоящими запросами раз в 2 минуты");
  health.discord = { ok: false, score: 0, checked: ago(0), fails_in_row: 2, detail: "dc-asset:tls dc-gw:tls" };
  await go("overview"); await reload();
  await shot("admin", 2400, "Discord упал: сторож это заметил");
  health.discord = { ok: true, score: 1, checked: ago(0), fails_in_row: 0 };
  await reload();
  await shot("admin", 2200, "И сам включил следующую стратегию из рейтинга");
  await go("rating");
  await shot("admin", 3000, "Стратегии: ночью роутер пробует новые и держит рейтинг");
  await go("vpn");
  await shot("admin", 2200, "VPN: TikTok, WhatsApp и нейросети идут через него на любом Wi-Fi");
  await go("vpn", "#sitesBox");
  await shot("admin", 1400, "Свой сайт через VPN: вставь ссылку");
  const link = "https://www.example.com/page";
  for (let n = 8; n < link.length + 7; n += 7) {
    await js(`const i=document.getElementById("siteLink"); i.focus(); i.value=${JSON.stringify(link.slice(0, n))}`);
    await shot("admin", 160, "Свой сайт через VPN: вставь ссылку");
  }
  await js(`document.getElementById("siteScope").value="lan"; document.getElementById("siteScope").focus()`);
  await shot("admin", 1500, "Выбери, в каком Wi-Fi пускать его через VPN");
  await js(`document.getElementById("siteAdd").click()`);
  await sleep(700);
  await js(`document.activeElement.blur(); scrollTo(0, document.body.scrollHeight)`);
  await shot("admin", 3000, "Готово: маршрут настроен, сайт проверен");
  await go("telegram");
  await shot("admin", 2400, "Telegram работает без прокси в приложениях");
  await go("lists");
  await shot("admin", 2000, "Свои домены для обхода без VPN");
  await go("settings"); await sleep(400);
  await shot("admin", 2600, "Настройки: время подбора, уведомления в Telegram, пароль");
  await js("scrollTo(0, document.body.scrollHeight)"); await sleep(150);
  await shot("admin", 2200, "Выбираешь, какие сервисы обходить");
  await go("log");
  await shot("admin", 2600, "Журнал: что и когда роутер починил сам");
  state.upgrade = { available: true, latest: "v1.5.0", notes: "- Что нового в этой версии, простыми словами", url: "" };
  await go("overview"); await reload();
  await shot("admin", 2600, "Вышла новая версия: обновление одной кнопкой");

  // бот
  await view(480, 640);
  await cdp("Page.navigate", { url: base + "/bot" });
  await sleep(500);
  const n = await js("return total()");
  for (let i = 0; i < n; i++) {
    const s = await js(`return step(${i})`);
    await shot("bot", s.ms, s.caption);
  }
  writeFileSync(join(out, "frames.json"), JSON.stringify(frames, null, 1));
  console.log(`кадров: админка ${frames.admin.length}, бот ${frames.bot.length}, папка ${out}`);
} finally {
  await cdp("Browser.close").catch(() => {});
  srv.close();
  await sleep(500);
  try { rmSync(profile, { recursive: true, force: true }); } catch { /* Chrome ещё держит файлы */ }
}
process.exit(0);
