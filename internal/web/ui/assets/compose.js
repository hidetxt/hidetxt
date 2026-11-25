import { seal } from "./crypto.mjs";
import qrcode from "./qrcode.mjs";
import { $, copyButton, fmtDate, postJson, show } from "./common.js";

const MAX = 100_000;
// control characters escape to six bytes each in JSON, so a text within MAX can still seal too large
const MAX_CT = 420_000;
const form = $("form");
const text = $("text");
const err = $("err");
const go = $("go");
const goLabel = $("go-label");
const fileEl = $("file");
let fileName = "";
let result = null;

function fail(msg) {
  err.textContent = msg;
  show(err, !!msg);
  if (msg) err.scrollIntoView({ block: "nearest" });
}

text.addEventListener("input", () => {
  $("count").textContent = text.value.length.toLocaleString("en");
  fail("");
});

$("upload").addEventListener("change", async (e) => {
  const f = e.target.files?.[0];
  e.target.value = "";
  if (!f) return;
  if (!/\.txt$/i.test(f.name) && f.type !== "text/plain") return fail("Only .txt files can be loaded.");
  if (f.size > 100_000) return fail("File is too large (max 100 KB).");
  const content = await f.text();
  if (content.length > MAX) return fail("This note is too large. Please shorten it.");
  text.value = content;
  text.dispatchEvent(new Event("input"));
  fileName = f.name.slice(0, 120);
  fileEl.textContent = fileName;
  show(fileEl, true);
});

form.addEventListener("submit", async (e) => {
  e.preventDefault();
  if (go.disabled) return;
  if (!text.value.trim()) return fail("Write something first.");
  if (text.value.length > MAX) return fail("This note is too large. Please shorten it.");
  fail("");
  go.disabled = true;
  goLabel.textContent = "Encrypting…";
  try {
    const pass = $("pass").value;
    const payload = fileName ? { t: text.value, n: fileName } : { t: text.value };
    const { key, body } = await seal(payload, pass);
    if (body.ct.length > MAX_CT) return fail("This note is too large. Please shorten it.");
    const views = Number($("views").value);
    const res = await postJson("/api/v1/notes", {
      ...body,
      expiresIn: Number($("expiry").value),
      views,
      receipt: $("receipt").checked,
    }).catch(() => null);
    if (!res) return fail("Could not reach the server. Check your connection and try again.");
    if (!res.ok) {
      const daily = res.data.error === "rate_limited_daily";
      const byStatus = {
        429: daily
          ? "You have reached today\u2019s limit for this connection. Please try again tomorrow."
          : "Too many notes in a short time. Please wait a minute.",
        413: "This note is too large. Please shorten it.",
        507: "The service is at capacity right now. Please try again later.",
      };
      return fail(byStatus[res.status] || `Could not create the note: ${res.data.error || res.status}`);
    }
    const base = location.origin;
    result = {
      link: `${base}/n/${res.data.id}#${key}`,
      status: `${base}/s/${res.data.id}#${res.data.manage}`,
    };
    const date = fmtDate(res.data.expiresAt);
    $("meta").textContent = [
      res.data.views === 1 ? "readable once" : `readable ${res.data.views} times`,
      `Expires ${date}`,
      pass ? "send the passphrase separately" : "",
    ]
      .filter(Boolean)
      .join(" · ");
    $("link").value = result.link;
    $("status").value = result.status;
    // wipe the plaintext from the form as soon as it is no longer needed
    form.reset();
    text.dispatchEvent(new Event("input"));
    fileName = "";
    show(fileEl, false);
    const qr = $("qr");
    qr.replaceChildren();
    show(qr, false);
    setQrLabel(false);
    show(form, false);
    show($("result"), true);
    $("link").focus();
    $("link").select();
  } finally {
    go.disabled = false;
    goLabel.textContent = "Create secret link";
  }
});

function setQrLabel(open) {
  const btn = $("qr-toggle");
  btn.setAttribute("aria-expanded", String(open));
  btn.querySelector("span").textContent = open ? "Hide QR code" : "Show QR code";
}

$("qr-toggle").addEventListener("click", () => {
  const box = $("qr");
  if (!box.firstChild) {
    const qr = qrcode(0, "M");
    qr.addData(result.link);
    qr.make();
    const n = qr.getModuleCount();
    const size = n + 8;
    const ns = "http://www.w3.org/2000/svg";
    const svg = document.createElementNS(ns, "svg");
    svg.setAttribute("viewBox", `0 0 ${size} ${size}`);
    svg.setAttribute("role", "img");
    svg.setAttribute("aria-label", "QR code of the secret link");
    let d = "";
    for (let r = 0; r < n; r++) for (let c = 0; c < n; c++) if (qr.isDark(r, c)) d += `M${c + 4} ${r + 4}h1v1h-1z`;
    const bg = document.createElementNS(ns, "rect");
    bg.setAttribute("width", size);
    bg.setAttribute("height", size);
    bg.setAttribute("fill", "#fff");
    const path = document.createElementNS(ns, "path");
    path.setAttribute("d", d);
    path.setAttribute("fill", "#000");
    svg.append(bg, path);
    box.append(svg);
  }
  const open = box.hidden;
  show(box, open);
  setQrLabel(open);
});

for (const btn of document.querySelectorAll("[data-copy]")) {
  btn.addEventListener("click", () => copyButton(btn, result[btn.dataset.copy]));
}

$("again").addEventListener("click", () => {
  result = null;
  show($("result"), false);
  show(form, true);
  text.focus();
});

// inside the site's frame: tell only that origin how tall the composer is, so it never scrolls inside
const parent = document.body.dataset.parent;
if (parent && window.top !== window) {
  new ResizeObserver(() => {
    // the body, not the document: the document is never shorter than the frame, so it could only grow
    window.parent.postMessage({ hidetxtHeight: Math.ceil(document.body.getBoundingClientRect().height) }, parent);
  }).observe(document.body);
}
