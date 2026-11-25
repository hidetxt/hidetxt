// The manage token lives in the #fragment of the private status link, so it never shows up in logs.
import { $, fmtDate, postJson, show } from "./common.js";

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

function render(st) {
  const dl = $("kv");
  dl.replaceChildren();
  const active = st.state === "unread" || st.state === "partially_read";
  row(dl, "Status", STATES[st.state] || st.state);
  row(dl, "Created", fmtDate(st.created));
  row(dl, active ? "Expires" : "Record kept until", fmtDate(st.expiresAt));
  row(dl, "Views left", `${active ? st.viewsLeft : 0} of ${st.views}`);
  if (st.reads) row(dl, "Opened at", ...(st.reads.length ? st.reads.map(fmtDate) : ["-"]));
  if (st.goneAt) row(dl, "Ciphertext deleted", fmtDate(st.goneAt));
  show(dl, true);
  show($("destroy"), active);
}

async function load() {
  fail("");
  show($("checking"), true);
  $("refresh").disabled = true;
  try {
    render(await call("status"));
  } catch (e) {
    show($("kv"), false);
    show($("destroy"), false);
    fail(e.message);
  } finally {
    show($("checking"), false);
    $("refresh").disabled = false;
  }
}

function confirming(on) {
  show($("confirm"), on);
  show($("tools"), !on);
}

$("refresh").addEventListener("click", load);
$("destroy").addEventListener("click", () => confirming(true));
$("cancel").addEventListener("click", () => confirming(false));
$("yes").addEventListener("click", async () => {
  confirming(false);
  try {
    await call("destroy");
    await load();
  } catch (e) {
    fail(e.message);
  }
});

if (!/^[A-Za-z0-9_-]{32}$/.test(token)) {
  show($("checking"), false);
  $("refresh").disabled = true;
  fail("This status link is incomplete (the part after # is missing).");
} else load();
