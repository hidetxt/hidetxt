// HideTXT client-side encryption. This is the exact file your browser runs - read it:
//   1. A random 256-bit key is generated in the browser.
//   2. The note is encrypted with AES-256-GCM (WebCrypto) using a key derived from it via HKDF.
//   3. Only the ciphertext, IV and a read token are uploaded. The key goes into the URL #fragment,
//      which browsers never send to the server. The read token is a second HKDF branch of the key:
//      it cannot decrypt anything, and the server opens the note only for it, so knowing the note id
//      alone cannot use up its views.
//   4. With a passphrase, PBKDF2-SHA256 (600,000 iterations) stretches it; one HKDF branch
//      is mixed into the encryption key, another becomes a verifier the server can check
//      (to limit guesses) but that cannot decrypt anything without the #fragment key.
const subtle = globalThis.crypto.subtle;
const enc = new TextEncoder();
const dec = new TextDecoder();
export const KDF_ITERATIONS = 600000;
// the server's own bounds: a changed server must not talk the reader into a weaker or endless stretch
export const KDF_MIN = 600000;
export const KDF_MAX = 10000000;
export const kdfInRange = (n) => Number.isInteger(n) && n >= KDF_MIN && n <= KDF_MAX;
const AAD = enc.encode("hidetxt:v1");

export function b64u(bytes) {
  let s = "";
  const b = new Uint8Array(bytes);
  for (let i = 0; i < b.length; i += 0x8000)
    s += String.fromCharCode.apply(null, b.subarray(i, i + 0x8000));
  return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}
export function unb64u(str) {
  const s = atob(str.replace(/-/g, "+").replace(/_/g, "/") + "===".slice((str.length + 3) % 4));
  const out = new Uint8Array(s.length);
  for (let i = 0; i < s.length; i++) out[i] = s.charCodeAt(i);
  return out;
}
const rand = (n) => globalThis.crypto.getRandomValues(new Uint8Array(n));
const concat = (a, b) => {
  const o = new Uint8Array(a.length + b.length);
  o.set(a);
  o.set(b, a.length);
  return o;
};

async function hkdf(ikm, info) {
  const k = await subtle.importKey("raw", ikm, "HKDF", false, ["deriveBits"]);
  return new Uint8Array(
    await subtle.deriveBits(
      { name: "HKDF", hash: "SHA-256", salt: new Uint8Array(32), info: enc.encode(info) },
      k,
      256,
    ),
  );
}
async function pbkdf2(pass, salt, iterations) {
  const base = await subtle.importKey("raw", pass, "PBKDF2", false, ["deriveBits"]);
  return new Uint8Array(
    await subtle.deriveBits({ name: "PBKDF2", hash: "SHA-256", salt, iterations }, base, 256),
  );
}
async function gcm(mode, raw, iv, data) {
  const key = await subtle.importKey("raw", raw, "AES-GCM", false, [mode]);
  return new Uint8Array(
    await subtle[mode]({ name: "AES-GCM", iv, additionalData: AAD }, key, data),
  );
}

/** Passphrase -> { encPart, auth } (auth is sent to the server, encPart never leaves the browser). */
export async function stretch(passphrase, saltB64, iterations = KDF_ITERATIONS) {
  const master = await pbkdf2(enc.encode(passphrase.normalize("NFC")), unb64u(saltB64), iterations);
  return {
    encPart: await hkdf(master, "hidetxt-pass-enc-v1"),
    auth: b64u(await hkdf(master, "hidetxt-pass-auth-v1")),
  };
}

/** Read token for the #fragment key: proves to the server that the reader holds the link. */
export async function readToken(keyB64) {
  return b64u(await hkdf(unb64u(keyB64), "hidetxt-read-v1"));
}

const aesKey = (urlKey, encPart) =>
  hkdf(encPart ? concat(urlKey, encPart) : urlKey, "hidetxt-note-v1");

/**
 * Encrypt a note. payload = { t: text, n?: file name }.
 * Returns { key } (goes into the #fragment only) and { body } (the only thing uploaded).
 */
export async function seal(payload, passphrase = "", iterations = KDF_ITERATIONS) {
  const urlKey = rand(32);
  const iv = rand(12);
  const body = { iv: b64u(iv), read: b64u(await hkdf(urlKey, "hidetxt-read-v1")) };
  let encPart = null;
  if (passphrase) {
    body.salt = b64u(rand(16));
    body.kdf = iterations;
    const s = await stretch(passphrase, body.salt, iterations);
    encPart = s.encPart;
    body.auth = s.auth;
  }
  const key = await aesKey(urlKey, encPart);
  body.ct = b64u(await gcm("encrypt", key, iv, enc.encode(JSON.stringify(payload))));
  return { key: b64u(urlKey), body };
}

/** Decrypt { ct, iv } with the fragment key (and passphrase-derived encPart if any). */
export async function open({ ct, iv }, keyB64, encPart = null) {
  const key = await aesKey(unb64u(keyB64), encPart);
  const pt = await gcm("decrypt", key, unb64u(iv), unb64u(ct));
  return JSON.parse(dec.decode(pt));
}
