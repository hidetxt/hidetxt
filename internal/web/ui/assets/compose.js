import { seal } from "./crypto.mjs";
import qrcode from "./qrcode.mjs";
import { $, busy, copyText, fmtDate, isBusy, postJson, show } from "./common.js";

const MAX = 100_000;
// control characters escape to six bytes each in JSON, so a text within MAX can still seal too large
const MAX_CT = 420_000;
const DAY = 86400;
const LIMITS = { views: [1, 100], expiry: [300, 30 * DAY] };
const DEFAULTS = { views: "1", expiry: "86400" };
const TEXT_EXT = /\.(txt|md|csv|json|log|xml|ya?ml)$/i;
const touch = matchMedia("(hover: none)").matches;

const form = $("form");
const text = $("text");
const result = $("result");
const fileEl = $("file");
const goBtns = [...form.querySelectorAll("[data-go]")];
const all = (sel, root = document) => [...root.querySelectorAll(sel)];
let fileName = "";
let links = null;

const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;
function expiryText(sec) {
  if (sec % DAY === 0) return plural(sec / DAY, "day", "days");
  if (sec % 3600 === 0) return plural(sec / 3600, "hour", "hours");
  return plural(sec / 60, "minute", "minutes");
}
const viewsText = (n) => (n === 1 ? "Once" : `${n} times`);

const invalid = (el, on) => (on ? el.setAttribute("aria-invalid", "true") : el.removeAttribute("aria-invalid"));

// errors: the text area's bar and the one above the sticky button on phones; the field gets a red border
function fail(msg, field) {
  for (const err of all("[data-err]")) {
    err.textContent = msg;
    show(err, !!msg);
  }
  invalid(text, !!msg && field === text);
  if (msg && field) field.focus();
}

function count() {
  $("count").textContent = text.value.length.toLocaleString("en");
}
// typing or pasting over the whole text replaces the loaded file
text.addEventListener("beforeinput", (e) => {
  const all = text.value && text.selectionStart === 0 && text.selectionEnd === text.value.length;
  if (fileName && all && e.inputType.startsWith("insert")) {
    fileName = "";
    show(fileEl, false);
  }
});
text.addEventListener("input", () => {
  count();
  if (text.value.trim()) fail("");
  // an emptied field no longer holds the loaded file
  else if (fileName) {
    fileName = "";
    show(fileEl, false);
  }
});

// ---- views and expiry: presets in the list, any other value in a small popover under it

const sel = { views: $("views"), expiry: $("expiry") };
const prev = { views: DEFAULTS.views, expiry: DEFAULTS.expiry };

function value(kind) {
  const s = sel[kind];
  return Number(s.value === "set" ? s.selectedOptions[0].dataset.n : s.value);
}

function setOption(kind, n) {
  const s = sel[kind];
  let opt = s.querySelector('option[value="set"]');
  if (!opt) {
    opt = Object.assign(document.createElement("option"), { value: "set" });
    s.insertBefore(opt, s.querySelector('option[value="custom"]'));
  }
  opt.dataset.n = String(n);
  opt.textContent = kind === "views" ? viewsText(n) : expiryText(n);
  s.value = "set";
}

function resetChoice(kind) {
  sel[kind].querySelector('option[value="set"]')?.remove();
  sel[kind].value = DEFAULTS[kind];
  prev[kind] = DEFAULTS[kind];
}

for (const box of all("[data-custom]")) {
  const kind = box.dataset.custom;
  const s = sel[kind];
  const num = box.querySelector("[data-num]");
  const unit = box.querySelector("[data-unit]");
  const range = box.querySelector("[data-range]");
  const rangeText = range.textContent;
  const field = box.closest(".field");
  const max = () => (unit ? Math.floor(LIMITS.expiry[1] / Number(unit.value)) : LIMITS.views[1]);

  const popError = (msg) => {
    range.textContent = msg || rangeText;
    range.classList.toggle("is-bad", !!msg);
    invalid(num, !!msg);
  };
  // digits only, and a number above the limit can't be typed
  const clamp = () => {
    const digits = num.value.replace(/\D/g, "");
    const v = digits === "" ? "" : String(Math.min(Number(digits), max()));
    if (v !== num.value) num.value = v;
    popError("");
  };
  num.addEventListener("input", clamp);
  unit?.addEventListener("change", clamp);

  const open = () => {
    closePops(box);
    // the value that is set now goes into the popover, so Done without changes keeps it
    const set = s.querySelector('option[value="set"]');
    if (prev[kind] === "set" && set) {
      const n = Number(set.dataset.n);
      if (unit) {
        const u = n % DAY === 0 ? DAY : n % 3600 === 0 ? 3600 : 60;
        unit.value = String(u);
        num.value = String(n / u);
      } else num.value = String(n);
    }
    popError("");
    show(box, true);
    num.focus();
    num.select();
  };
  const close = (restore) => {
    if (box.hidden) return;
    show(box, false);
    if (restore) s.value = prev[kind];
    popError("");
    // on iOS a focused list opens its picker again, so phones just close the keyboard
    if (touch) document.activeElement?.blur();
    else s.focus();
  };
  box.cancel = () => close(true);

  s.addEventListener("change", () => {
    if (s.value === "custom") return open();
    // a preset picked while the popover is open replaces the custom value
    show(box, false);
    popError("");
    prev[kind] = s.value;
    s.querySelector('option[value="set"]')?.remove();
    if (s.value === "") s.value = DEFAULTS[kind];
  });

  // true once the typed value is set; a wrong value stays in the popover with its error
  const apply = () => {
    const n = Number(num.value);
    let msg = "";
    if (num.value === "" || n < 1) msg = kind === "views" ? "Enter a number from 1 to 100." : "Enter a number.";
    const v = unit ? n * Number(unit.value) : n;
    if (!msg && kind === "expiry" && v < LIMITS.expiry[0]) msg = `${expiryText(v)} is too short, the minimum is 5 minutes.`;
    if (msg) {
      popError(msg);
      num.focus();
      return false;
    }
    setOption(kind, v);
    prev[kind] = "set";
    close(false);
    return true;
  };
  box.apply = () => box.hidden || apply();
  box.querySelector("[data-done]").addEventListener("click", apply);
  box.querySelector("[data-cancel]").addEventListener("click", () => close(true));
  box.addEventListener("keydown", (e) => {
    if (e.key === "Escape") {
      e.preventDefault();
      close(true);
    } else if (e.key === "Enter" && (e.target === num || e.target === unit)) {
      // Enter in the field is Done; on the buttons it does what the button says
      e.preventDefault();
      apply();
    }
  });
  // a click or focus outside the field is a Cancel; "Create secret link" applies the typed value instead
  const outside = (e) => {
    if (!box.hidden && !field.contains(e.target) && !e.target.closest?.("[data-go]")) close(true);
  };
  document.addEventListener("pointerdown", outside, true);
  document.addEventListener("focusin", outside, true);
}

function closePops(except) {
  for (const b of all("[data-custom]")) if (b !== except) b.cancel?.();
}

// ---- passphrase eye and the status link switch

const pass = $("pass");
const eye = $("eye");
function setEye(on) {
  pass.type = on ? "text" : "password";
  eye.setAttribute("aria-pressed", String(on));
  eye.setAttribute("aria-label", on ? "Hide passphrase" : "Show passphrase");
}
eye.addEventListener("click", () => setEye(pass.type === "password"));

const receipt = $("receipt");
const receiptOn = () => receipt.getAttribute("aria-checked") === "true";
receipt.addEventListener("click", () => receipt.setAttribute("aria-checked", String(!receiptOn())));

// ---- hints: a tooltip above the field name on hover; on touch a tap on the name shows it

const frameTop = () => window.frameElement?.getBoundingClientRect().top ?? 0;
for (const name of all("[data-tip-name]")) {
  const field = name.closest(".field, .sw-field");
  const tip = field.querySelector(".opt-hint");
  const place = () => {
    const f = field.getBoundingClientRect();
    const n = name.getBoundingClientRect();
    const w = tip.offsetWidth;
    const mid = n.left + n.width / 2 - f.left;
    const x = Math.max(0, Math.min(mid - w / 2, f.width - w));
    field.style.setProperty("--tip-x", `${x}px`);
    field.style.setProperty("--caret-x", `${mid - x - 6}px`);
    field.style.setProperty("--tip-bottom", `${f.bottom - n.top + 8}px`);
    // nothing is drawn above the top of the document (the frame's top on the home page): the hint goes under the name
    field.classList.toggle("tip-below", n.top + scrollY - tip.offsetHeight - 12 < 0);
  };
  field.addEventListener("mouseover", place);
  if (!touch) continue;
  let timer;
  name.addEventListener("click", (e) => {
    // the switch name is part of the switch: it still toggles
    if (!name.closest(".sw")) e.preventDefault();
    const on = !field.classList.contains("is-tip");
    for (const f of all(".is-tip")) f.classList.remove("is-tip");
    if (!on) return;
    place();
    field.classList.add("is-tip");
    clearTimeout(timer);
    timer = setTimeout(() => field.classList.remove("is-tip"), 4000);
  });
}
if (touch) {
  document.addEventListener("pointerdown", (e) => {
    if (!e.target.closest("[data-tip-name]")) for (const f of all(".is-tip")) f.classList.remove("is-tip");
  });
}

// ---- text files: a button or a drop anywhere on the form; only the text goes into the note

function showFile(name, cut) {
  fileName = name.slice(0, 120);
  fileEl.textContent = cut ? `${fileName}, cut to 100,000 characters` : fileName;
  show(fileEl, true);
}

let badTimer;
const drop = $("drop");
const dropTitle = $("drop-title");
function badFile(name) {
  clearTimeout(badTimer);
  drop.classList.add("is-bad");
  dropTitle.textContent = `${name} can't be loaded`;
  show(drop, true);
  badTimer = setTimeout(() => {
    show(drop, false);
    drop.classList.remove("is-bad");
    dropTitle.textContent = "Drop a text file here";
  }, 3000);
}

async function loadFile(f) {
  if (!f) return;
  if (!TEXT_EXT.test(f.name)) return badFile(f.name);
  // a huge file is never read whole: four bytes per character is the most UTF-8 needs for 100,000
  const body = await f.slice(0, MAX * 4).text();
  const cut = body.length > MAX || f.size > MAX * 4;
  text.value = body.slice(0, MAX);
  showFile(f.name, cut);
  count();
  fail("");
  text.focus();
  text.setSelectionRange(0, 0);
  text.scrollTop = 0;
}

$("upload").addEventListener("change", (e) => {
  const f = e.target.files?.[0];
  e.target.value = "";
  loadFile(f);
});

let depth = 0;
const hasFile = (e) => [...(e.dataTransfer?.types || [])].includes("Files");
form.addEventListener("dragenter", (e) => {
  if (!hasFile(e)) return;
  e.preventDefault();
  depth++;
  clearTimeout(badTimer);
  drop.classList.remove("is-bad");
  dropTitle.textContent = "Drop a text file here";
  show(drop, true);
});
form.addEventListener("dragover", (e) => {
  if (!hasFile(e)) return;
  e.preventDefault();
  e.dataTransfer.dropEffect = "copy";
});
form.addEventListener("dragleave", () => {
  if (--depth > 0) return;
  depth = 0;
  show(drop, false);
});
form.addEventListener("drop", (e) => {
  if (!hasFile(e)) return;
  e.preventDefault();
  depth = 0;
  show(drop, false);
  loadFile(e.dataTransfer.files[0]);
});
// a file dropped next to the form must not open in the tab
addEventListener("dragover", (e) => hasFile(e) && e.preventDefault());
addEventListener("drop", (e) => hasFile(e) && e.preventDefault());

// ---- create

function setBusy(on) {
  for (const b of goBtns) {
    busy(b, on);
    b.querySelector("span").textContent = on ? "Encrypting…" : "Create secret link";
  }
}

form.addEventListener("submit", async (e) => {
  e.preventDefault();
  if (isBusy(goBtns[0])) return;
  for (const b of all("[data-custom]")) if (!b.apply()) return;
  if (!text.value.trim()) return fail("Write or paste the note first.", text);
  fail("");
  setBusy(true);
  try {
    const payload = fileName ? { t: text.value, n: fileName } : { t: text.value };
    const { key, body } = await seal(payload, pass.value);
    if (body.ct.length > MAX_CT) return fail("This note is too large. Please shorten it.", text);
    const res = await postJson("/api/v1/notes", {
      ...body,
      expiresIn: value("expiry"),
      views: value("views"),
      receipt: receiptOn(),
    }).catch(() => null);
    if (!res) return fail("Could not reach the server. Check your connection and try again.");
    if (!res.ok) {
      const daily = res.data.error === "rate_limited_daily";
      const byStatus = {
        429: daily
          ? "You have reached today’s limit for this connection. Please try again tomorrow."
          : "Too many notes in a short time. Please wait a minute.",
        413: "This note is too large. Please shorten it.",
        507: "The service is at capacity right now. Please try again later.",
      };
      return fail(byStatus[res.status] || `Could not create the note: ${res.data.error || res.status}`);
    }
    showResult(res.data, key, value("expiry"));
  } finally {
    setBusy(false);
  }
});

function chip(iconFrom, label) {
  const li = document.createElement("li");
  const svg = iconFrom.querySelector("svg")?.cloneNode(true);
  if (svg) li.append(svg);
  li.append(label);
  return li;
}

function showResult(data, key, expiresIn) {
  const base = location.origin;
  links = { link: `${base}/n/${data.id}#${key}`, status: `${base}/s/${data.id}#${data.manage}` };
  const on = receiptOn();
  const names = all("[data-tip-name]");
  $("chips").replaceChildren(
    chip(names[1], data.views === 1 ? "1 view" : `${data.views} views`),
    chip(names[0], `Expires in ${expiryText(expiresIn)}`),
    chip(names[2], pass.value ? "With passphrase" : "No passphrase"),
    chip(names[3], on ? "Status link on" : "Status link off"),
  );
  $("chips").children[1].title = `Expires ${fmtDate(data.expiresAt)}`;
  $("link").textContent = links.link;
  $("status").value = links.status;
  show($("statusbox"), on);
  // wipe the plaintext and the settings as soon as they are no longer needed
  clearForm();
  show(form, false);
  show(result, true);
  // the result is shorter than the form, so on a phone the page stays scrolled below the link; bring its top back
  const top = result.getBoundingClientRect().top + frameTop();
  if (top < 0) (window.frameElement ?? result).scrollIntoView({ block: "start" });
  result.focus({ preventScroll: true });
}

function clearForm() {
  form.reset();
  for (const k of ["views", "expiry"]) resetChoice(k);
  for (const b of all("[data-custom]")) show(b, false);
  setEye(false);
  receipt.setAttribute("aria-checked", "false");
  fileName = "";
  show(fileEl, false);
  fail("");
  count();
}

// ---- second step

let audio;
// a short soft two-note chime, no audio file
function ding() {
  try {
    audio ??= new AudioContext();
    const now = audio.currentTime;
    [880, 1320].forEach((hz, i) => {
      const o = audio.createOscillator();
      const g = audio.createGain();
      const t = now + i * 0.07;
      o.type = "sine";
      o.frequency.value = hz;
      g.gain.setValueAtTime(0.0001, t);
      g.gain.exponentialRampToValueAtTime(0.12, t + 0.01);
      g.gain.exponentialRampToValueAtTime(0.0001, t + 0.18);
      o.connect(g).connect(audio.destination);
      o.start(t);
      o.stop(t + 0.2);
    });
  } catch {
    // no audio in this browser
  }
}

function selectText(el) {
  if (el.select) return el.select();
  const r = document.createRange();
  r.selectNodeContents(el);
  getSelection().removeAllRanges();
  getSelection().addRange(r);
}

const checkSvg = document.querySelector(".ticket__ok svg");
// the label and icon change inside the button for 1.5 s; the button keeps its width
function flash(btn, ok, okLabel = "Copied") {
  const span = btn.querySelector("span");
  const icon = btn.querySelector("svg");
  btn.dataset.label ??= span.textContent;
  btn.iconPaths ??= icon.innerHTML;
  span.textContent = ok ? okLabel : "Failed";
  icon.innerHTML = ok ? checkSvg.innerHTML : btn.iconPaths;
  if (ok) ding();
  clearTimeout(btn.timer);
  btn.timer = setTimeout(() => {
    span.textContent = btn.dataset.label;
    icon.innerHTML = btn.iconPaths;
  }, 1500);
}

for (const btn of all("[data-copy]")) {
  btn.addEventListener("click", async () => {
    const ok = await copyText(links[btn.dataset.copy]);
    // a failed copy leaves the text selected, ready for a manual copy
    if (!ok) selectText($(btn.dataset.copy));
    flash(btn, ok);
  });
}

// a tap on the status field selects all of it; its start is what people check
const statusField = $("status");
statusField.addEventListener("focus", () => {
  statusField.setSelectionRange(0, statusField.value.length);
  statusField.scrollLeft = 0;
});

// the system share sheet where there is one, otherwise a copy
const share = $("share");
share.addEventListener("click", async () => {
  if (navigator.share) {
    try {
      await navigator.share({ url: links.link });
      return;
    } catch (e) {
      // the share sheet was closed; any other failure falls back to a copy
      if (e?.name === "AbortError") return;
    }
  }
  flash(share, await copyText(links.link), "Link copied");
});

const qrBtn = $("qr-toggle");
function setQr(open) {
  qrBtn.setAttribute("aria-expanded", String(open));
  qrBtn.querySelector("span").textContent = open ? "Hide QR" : "QR code";
  show($("qr"), open);
}
qrBtn.addEventListener("click", () => {
  const img = $("qr-img");
  if (!img.firstChild) {
    const qr = qrcode(0, "M");
    qr.addData(links.link);
    qr.make();
    const n = qr.getModuleCount();
    const size = n + 4;
    const ns = "http://www.w3.org/2000/svg";
    const svg = document.createElementNS(ns, "svg");
    svg.setAttribute("viewBox", `0 0 ${size} ${size}`);
    svg.setAttribute("role", "img");
    svg.setAttribute("aria-label", "QR code of the secret link");
    let d = "";
    for (let r = 0; r < n; r++) for (let c = 0; c < n; c++) if (qr.isDark(r, c)) d += `M${c + 2} ${r + 2}h1v1h-1z`;
    const bg = document.createElementNS(ns, "rect");
    bg.setAttribute("width", size);
    bg.setAttribute("height", size);
    bg.setAttribute("fill", "#fff");
    const path = document.createElementNS(ns, "path");
    path.setAttribute("d", d);
    path.setAttribute("fill", "#000");
    svg.append(bg, path);
    img.append(svg);
  }
  setQr(qrBtn.getAttribute("aria-expanded") !== "true");
});

$("again").addEventListener("click", () => {
  links = null;
  $("link").textContent = "";
  $("status").value = "";
  $("qr-img").replaceChildren();
  setQr(false);
  show(result, false);
  show(form, true);
  text.focus();
});

// ---- phones: the button sticks to the bottom of the screen, also when the form sits in the site's frame

const sticky = $("sticky");
const phone = matchMedia("(max-width: 860px)");
// inline on a site page (the home page): the bar leaves the screen with the end of the form, not with the page
const inline = form.closest(".cform.inline")?.querySelector(".fx-wrap");
// on /new it stops at the end of main, whose bottom padding is its room, so it never floats over the footer
const anchor = inline || form.closest("main");
function placeSticky() {
  const frame = window.frameElement;
  if ((!frame && !anchor) || !phone.matches) return sticky.style.removeProperty("bottom");
  if (!frame) {
    const vv = window.visualViewport;
    const seen = vv ? vv.offsetTop + vv.height : window.innerHeight;
    sticky.style.bottom = `${Math.max(0, seen - anchor.getBoundingClientRect().bottom)}px`;
    return;
  }
  // same origin: the frame is as tall as the form, so lift the bar to the bottom of the visible page
  const vv = window.parent.visualViewport;
  const seen = vv ? vv.offsetTop + vv.height : window.parent.innerHeight;
  const below = frame.getBoundingClientRect().bottom - seen;
  const most = frame.clientHeight - sticky.offsetHeight;
  sticky.style.bottom = `${Math.max(0, Math.min(below, most))}px`;
}
try {
  const host = window.frameElement ? window.parent : anchor ? window : null;
  if (host) {
    for (const ev of ["scroll", "resize"]) host.addEventListener(ev, placeSticky, { passive: true });
    host.visualViewport?.addEventListener("resize", placeSticky);
  }
} catch {
  // a frame from another origin: the bar stays at the end of the form
}
new ResizeObserver(placeSticky).observe(document.body);
// the site sets the frame's height after the form reports it
addEventListener("resize", placeSticky);
// with the keyboard open the bar would cover the field being typed in
if (touch) {
  form.addEventListener("focusin", (e) => {
    if (e.target.matches("textarea, input:not([type=file])")) sticky.classList.add("is-off");
  });
  // it comes back a moment later, so a tap that closed the keyboard can't land on it
  let back;
  form.addEventListener("focusout", () => {
    clearTimeout(back);
    back = setTimeout(() => {
      if (!form.contains(document.activeElement) || !document.activeElement.matches("textarea, input:not([type=file])"))
        sticky.classList.remove("is-off");
    }, 400);
  });
}

// inside the site's frame: tell only that origin how tall the composer is, so it never scrolls inside
const parent = document.body.dataset.parent === "self" ? location.origin : document.body.dataset.parent;
if (parent && window.top !== window) {
  new ResizeObserver(() => {
    // the body, not the document: the document is never shorter than the frame, so it could only grow
    window.parent.postMessage({ hidetxtHeight: Math.ceil(document.body.getBoundingClientRect().height) }, parent);
  }).observe(document.body);
}

count();

// this script can run before the page's stylesheet has arrived; transitions wait for it, or hints and buttons
// would animate from their unstyled look on the first frame
const ready = () => requestAnimationFrame(() => form.closest(".cform").classList.add("is-ready"));
if (document.readyState === "complete") ready();
else addEventListener("load", ready, { once: true });
