// Shared by the three pages: JSON calls, copy with a fallback and its chime, the "Copied" label.
export async function postJson(url, body) {
  const res = await fetch(url, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
    cache: "no-store",
  });
  const data = await res.json().catch(() => ({}));
  return { status: res.status, ok: res.ok, data };
}

// true only when something really reached the clipboard
export async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    // no clipboard API, or the browser refused it: try the old way
  }
  const prev = document.activeElement;
  const ta = Object.assign(document.createElement("textarea"), { value: text });
  document.body.append(ta);
  ta.select();
  let ok = false;
  try {
    ok = document.execCommand("copy");
  } catch {
    ok = false;
  }
  ta.remove();
  prev?.focus?.();
  return ok;
}

let audio;
// a short soft two-note chime, no audio file
export function ding() {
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

// select the visible text so a manual copy is one keystroke away
function selectAll(el) {
  if (el.select) {
    el.focus();
    el.select();
    return;
  }
  const range = document.createRange();
  range.selectNodeContents(el);
  getSelection().removeAllRanges();
  getSelection().addRange(range);
}

const timers = new WeakMap();
export async function copyButton(btn, text, target) {
  const ok = await copyText(text);
  if (ok) ding();
  if (!ok && target) selectAll(target);
  const span = btn.querySelector("span");
  if (!span.dataset.label) span.dataset.label = span.textContent;
  span.textContent = ok ? "Copied" : /Mac|iP/.test(navigator.platform) ? "Press \u2318C" : "Press Ctrl+C";
  // the page's own check mark stands in for the copy icon while "Copied" shows
  const icon = btn.querySelector("svg");
  if (!ok) {
    // a failure right after a success must not keep the success mark
    btn.querySelector("[data-copied]")?.remove();
    if (icon) icon.style.display = "";
  }
  const check = ok && icon && document.querySelector(".composer__ok svg")?.cloneNode(true);
  if (check && !btn.querySelector("[data-copied]")) {
    check.dataset.copied = "1";
    icon.style.display = "none";
    icon.after(check);
  }
  clearTimeout(timers.get(btn));
  timers.set(
    btn,
    setTimeout(
      () => {
        span.textContent = span.dataset.label;
        btn.querySelector("[data-copied]")?.remove();
        if (icon) icon.style.display = "";
      },
      ok ? 1600 : 4000,
    ),
  );
}

// busy buttons stay in full colour and keep focus, unlike disabled ones
export function busy(btn, on) {
  if (on) btn.setAttribute("aria-busy", "true");
  else btn.removeAttribute("aria-busy");
}
export const isBusy = (btn) => btn.getAttribute("aria-busy") === "true";

export const $ = (sel, root = document) => root.querySelector(`[data-${sel}]`);

export function show(el, on) {
  el.hidden = !on;
}

export const fmtDate = (iso) =>
  // English like the rest of the page; the time zone stays the reader's
  new Date(iso).toLocaleString("en-US", { dateStyle: "medium", timeStyle: "short" });

// The name comes from the decrypted note, so the sender controls it: keep a bare inert text-file name or fall back.
// .csv and .xml can run formulas or scripts when opened, so they are saved as .txt.
export function txtName(name) {
  const base = String(name || "").split(/[\\/]/).pop().replace(/[\u0000-\u001f\u007f\u200e\u200f\u202a-\u202e\u2066-\u2069"<>:|?*]/g, "").trim().slice(0, 120);
  if (/^[^.].*\.(csv|xml)$/i.test(base)) return `${base}.txt`;
  return /^[^.].*\.(txt|md|json|log|ya?ml)$/i.test(base) ? base : "note.txt";
}

// passphrase fields: show or hide what was typed
for (const t of globalThis.document?.querySelectorAll("[data-pass-toggle]") ?? []) {
  t.addEventListener("click", () => {
    const input = t.parentElement.querySelector("input");
    const shown = input.type === "password";
    input.type = shown ? "text" : "password";
    t.setAttribute("aria-pressed", String(shown));
    t.setAttribute("aria-label", shown ? "Hide passphrase" : "Show passphrase");
  });
}

// site header menu and scrolled state, as on the site; globalThis because unit tests import this in Node
// on the site's own pages (the home page loads this through compose.js) Vue runs the header itself
const hdr = globalThis.document?.querySelector(".hdr:not(#__nuxt .hdr)");
const menu = hdr?.querySelector(".menu-btn");
if (menu) {
  const setOpen = (open) => {
    hdr.classList.toggle("is-open", open);
    menu.setAttribute("aria-expanded", String(open));
  };
  // the list comes before the button in the markup, so focus moves into it when the menu opens
  menu.addEventListener("click", () => {
    setOpen(!hdr.classList.contains("is-open"));
    if (hdr.classList.contains("is-open")) hdr.querySelector("#nav a")?.focus();
  });
  addEventListener("keydown", (e) => {
    if (e.key !== "Escape" || !hdr.classList.contains("is-open")) return;
    setOpen(false);
    menu.focus();
  });
  const onScroll = () => hdr.classList.toggle("is-scrolled", scrollY > 4);
  addEventListener("scroll", onScroll, { passive: true });
  onScroll();
}
