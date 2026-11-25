// Shared by the three pages: JSON calls, copy with a fallback, the "Copied" label.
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

export async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    const ta = Object.assign(document.createElement("textarea"), { value: text });
    document.body.append(ta);
    ta.select();
    document.execCommand("copy");
    ta.remove();
  }
}

const timers = new WeakMap();
export async function copyButton(btn, text) {
  await copyText(text);
  const span = btn.querySelector("span");
  if (!span.dataset.label) span.dataset.label = span.textContent;
  span.textContent = "Copied";
  clearTimeout(timers.get(btn));
  timers.set(btn, setTimeout(() => (span.textContent = span.dataset.label), 1600));
}

export const $ = (sel, root = document) => root.querySelector(`[data-${sel}]`);

export function show(el, on) {
  el.hidden = !on;
}

export const fmtDate = (iso) =>
  new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

// The name comes from the decrypted note, so the sender controls it: keep a bare *.txt name or fall back.
export function txtName(name) {
  const base = String(name || "").split(/[\\/]/).pop().replace(/[\u0000-\u001f\u007f\u200e\u200f\u202a-\u202e\u2066-\u2069"<>:|?*]/g, "").trim().slice(0, 120);
  return /^[^.].*\.txt$/i.test(base) ? base : "note.txt";
}
