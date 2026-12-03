// The manage token lives in the #fragment of the private status link, so it never shows up in logs.
import { $, busy, fmtDate, postJson, show } from "./common.js";

const id = location.pathname.split("/")[2] || "";
const STATES = {
  unread: "Not read yet",
  partially_read: "Opened, views remaining",
  read: "Read - ciphertext deleted",
  expired: "Expired unread",
  destroyed: "Destroyed by you",
  locked: "Destroyed after wrong passphrases",
  expired_read: "Opened, then expired",
};
const token = location.hash.slice(1);
const err = $("err");

function fail(msg) {
  err.textContent = msg;
  show(err, !!msg);
}

async function call(action) {
  const res = await postJson(`/api/v1/notes/${encodeURIComponent(id)}/${action}`, { token }).catch(() => null);
  if (!res) throw new Error("Could not reach the server. Check your connection and try again.");
  if (res.status === 404) throw new Error("No record found. The status link is wrong, or the note expired and its record was removed.");
  if (res.status === 429) throw new Error("Too many requests. Please wait a minute.");
  if (!res.ok) throw new Error(`Error: ${res.data.error || res.status}`);
  return res.data;
}

function row(dl, term, ...values) {
  const dt = document.createElement("dt");
  dt.textContent = term;
  const dd = document.createElement("dd");
  for (const v of values) {
    const span = document.createElement(values.length > 1 ? "span" : "b");
    if (values.length > 1) span.className = "block";
    span.textContent = v;
    dd.append(span);
  }
  dl.append(dt, dd);
}

// the sender usually keeps this page open waiting for the read; a finished note also shows in the tab title
let active = false;
const baseTitle = document.title;

function render(st) {
  const dl = $("kv");
  dl.replaceChildren();
  active = st.state === "unread" || st.state === "partially_read";
  document.title = active ? baseTitle : `${STATES[st.state] || st.state} - ${baseTitle}`;
  row(dl, "Status", STATES[st.state] || st.state);
  row(dl, "Created", fmtDate(st.created));
  row(dl, active ? "Expires" : "Record kept until", fmtDate(st.expiresAt));
  row(dl, "Views left", `${active ? st.viewsLeft : 0} of ${st.views}`);
  if (st.reads) row(dl, "Opened at", ...(st.reads.length ? st.reads.map(fmtDate) : ["-"]));
  if (st.goneAt) row(dl, "Ciphertext deleted", fmtDate(st.goneAt));
  show(dl, true);
  show($("destroy"), active);
  $("checked").textContent = `Checked at ${new Date().toLocaleTimeString("en-US", { hour: "numeric", minute: "2-digit" })}`;
}

// one status request at a time; a caller that needs fresh data waits for the running one, then asks again
let inflight = null;
function load() {
  inflight ??= check().finally(() => (inflight = null));
  return inflight;
}

async function check() {
  const btn = $("refresh");
  fail("");
  // the first check has nothing to show yet; a refresh keeps the table and shows it on the button
  show($("checking"), $("kv").hidden);
  busy(btn, true);
  try {
    render(await call("status"));
  } catch (e) {
    show($("kv"), false);
    show($("destroy"), false);
    fail(e.message);
  } finally {
    show($("checking"), false);
    busy(btn, false);
  }
}

function confirming(on) {
  show($("confirm"), on);
  show($("tools"), !on);
  // the safe choice gets focus; closing returns it where it was
  if (on) $("cancel").focus();
  else if (!$("destroy").hidden) $("destroy").focus();
}

$("refresh").addEventListener("click", load);
$("destroy").addEventListener("click", () => confirming(true));
$("cancel").addEventListener("click", () => confirming(false));
$("yes").addEventListener("click", async () => {
  confirming(false);
  try {
    await call("destroy");
    // a refresh started before the destroy would paint the old state
    await inflight;
    await load();
    $("refresh").focus();
  } catch (e) {
    fail(e.message);
  }
});

// check again every 30 s while the page is visible and the note can still change; never under an open confirm
const quiet = () => document.visibilityState === "visible" && active && $("confirm").hidden;
setInterval(() => quiet() && load(), 30_000);
document.addEventListener("visibilitychange", () => quiet() && load());

if (!/^[A-Za-z0-9_-]{32}$/.test(token)) {
  show($("checking"), false);
  $("refresh").disabled = true;
  fail("This status link is incomplete (the part after # is missing).");
} else load();
