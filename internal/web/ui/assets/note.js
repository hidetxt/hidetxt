// Reading is a POST behind a click, so link-preview bots (GET only) can't burn notes.
// The key comes from location.hash and never leaves this page.
import { kdfInRange, open, readToken, stretch } from "./crypto.mjs";
import { $, busy, copyButton, fmtDate, isBusy, postJson, show, txtName } from "./common.js";

const id = location.pathname.split("/")[2] || "";
const cards = ["loading", "gone", "unavailable", "ready", "plain"];
const baseTitle = document.title;
const only = (name) => {
  cards.forEach((c) => show($(c), c === name));
  // the tab keeps the page's first title otherwise, which promises a note that is gone
  const head = name === "gone" || name === "unavailable" ? $(name).querySelector("h1").textContent : "";
  document.title = head ? baseTitle.replace("You've received a secret note", head) : baseTitle;
};
const err = $("err");
let key = "";
let read = "";
let meta = null;
let plain = null;
const goneText = $("gone-text").textContent;
const goneHint = $("gone-hint").textContent;

function fail(msg) {
  err.textContent = msg;
  show(err, !!msg);
}

function unavailable(msg) {
  if (msg) $("unavailable-text").textContent = msg;
  only("unavailable");
}

async function load() {
  only("loading");
  $("gone-text").textContent = goneText;
  $("gone-hint").textContent = goneHint;
  key = location.hash.slice(1);
  if (!window.crypto?.subtle) {
    $("retry").hidden = true;
    return unavailable("This page needs a secure (HTTPS) connection to decrypt the note.");
  }
  // without a whole key there is nothing to ask the server for
  if (!/^[A-Za-z0-9_-]{43}$/.test(key)) return only("gone");
  read = await readToken(key);
  const res = await postJson(`/api/v1/notes/${encodeURIComponent(id)}/meta`, { read }).catch(() => null);
  if (!res) return unavailable("Could not reach the server. Check your connection and try again.");
  if (res.status === 404) return only("gone");
  if (res.status === 429) return unavailable("Too many attempts. Please wait a minute and try again.");
  if (!res.ok) return unavailable();
  meta = res.data;
  const date = fmtDate(meta.expiresAt);
  const intro = $("intro");
  if (meta.viewsLeft === 1) {
    const b = document.createElement("b");
    b.textContent = "self-destruct after you read it.";
    intro.replaceChildren("This note will ", b, ` Make sure you are ready to copy what you need. It expires on ${date} if no one reads it.`);
  } else {
    intro.textContent = `This note can be opened ${meta.viewsLeft} more times, then it self-destructs. It expires on ${date}.`;
  }
  $("reveal-label").textContent = meta.viewsLeft === 1 ? "Read and destroy note" : "Read note";
  show($("pass-field"), meta.hasPassword);
  only("ready");
}

async function reveal() {
  const btn = $("reveal");
  if (isBusy(btn)) return;
  fail("");
  busy(btn, true);
  const label = $("reveal-label");
  const idle = label.textContent;
  try {
    let encPart = null;
    let auth;
    if (meta.hasPassword) {
      const pass = $("pass").value;
      if (!pass) {
        $("pass").focus();
        return fail("Enter the passphrase the sender gave you.");
      }
      label.textContent = "Checking passphrase…";
      if (!kdfInRange(meta.kdf)) {
        return fail("This note's passphrase settings are outside the safe range, so it was not opened. Ask the sender to create it again.");
      }
      ({ encPart, auth } = await stretch(pass, meta.salt, meta.kdf));
    }
    label.textContent = "Decrypting…";
    const res = await postJson(`/api/v1/notes/${encodeURIComponent(id)}/open`, auth ? { read, auth } : { read }).catch(() => null);
    if (!res) return fail("Could not reach the server. Check your connection and try again.");
    if (res.status === 403) {
      const n = res.data.attemptsLeft;
      // ready for the next try without a click into the field
      $("pass").focus();
      $("pass").select();
      return fail(`Wrong passphrase. ${n} ${n === 1 ? "attempt" : "attempts"} left before the note is destroyed.`);
    }
    if (res.status === 410) {
      $("gone-text").textContent = "Too many wrong passphrases were entered, so the note has been destroyed. There is nothing left to recover - not even by us.";
      $("gone-hint").textContent = "Ask the sender for a new note and the right passphrase.";
      only("gone");
      // the button that had focus is gone; land on the heading that says why
      return $("gone-title").focus();
    }
    if (res.status === 404) {
      // read in another tab meanwhile
      only("gone");
      return $("gone-title").focus();
    }
    if (res.status === 429) return fail("Too many attempts. Please wait a minute.");
    if (!res.ok) return fail(`Something went wrong (${res.data.error || res.status}).`);
    try {
      plain = await open(res.data, key, encPart);
    } catch {
      const gone = res.data.viewsLeft === 0;
      if (gone) show(btn, false);
      return fail("The note could not be decrypted: the link's key is wrong or incomplete." + (gone ? " The note has been deleted from the server." : ""));
    }
    $("pass").value = "";
    // the key is useless now; drop it from the address bar and history
    history.replaceState(history.state, "", location.pathname);
    $("secret").textContent = plain.t;
    $("plain-title").textContent = plain.n ? `Decrypted in your browser - ${txtName(plain.n)}` : "Decrypted in your browser";
    // the label names the type the file is saved as (.md stays .md)
    $("download").querySelector("span").textContent = `Download .${txtName(plain.n).split(".").pop()}`;
    const left = res.data.viewsLeft;
    $("left").textContent =
      left > 0
        ? `This note can be opened ${left} more ${left === 1 ? "time" : "times"}.`
        : "Deleted from our server. Copy it before you leave this page.";
    only("plain");
  } finally {
    busy(btn, false);
    label.textContent = idle;
  }
}

$("reveal").addEventListener("click", reveal);
$("pass").addEventListener("keydown", (e) => e.key === "Enter" && reveal());
$("retry").addEventListener("click", load);
$("hide").addEventListener("click", (e) => {
  const btn = e.currentTarget;
  const hide = btn.getAttribute("aria-pressed") !== "true";
  btn.setAttribute("aria-pressed", String(hide));
  btn.querySelector("span").textContent = hide ? "Show text" : "Hide text";
  $("secret-box").classList.toggle("is-hidden", hide);
  show($("hidden-msg"), hide);
});
$("copy").addEventListener("click", (e) => copyButton(e.currentTarget, plain.t, $("secret")));
$("download").addEventListener("click", () => {
  const a = Object.assign(document.createElement("a"), {
    href: URL.createObjectURL(new Blob([plain.t], { type: "text/plain" })),
    download: txtName(plain.n),
  });
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 1000);
});
// the full link may be pasted into a tab that first opened it without the key
addEventListener("hashchange", () => !plain && load());
load();
