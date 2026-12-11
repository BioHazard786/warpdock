// AES-256-GCM envelope shared with the Go engine (protocol/PROTOCOL.md):
// v1:<base64url nonce>:<base64url ciphertext||tag>, key = SHA-256(WARPDOCK_INTERNAL_KEY).
const NONCE_BYTES = 12;

const toB64Url = (bytes: Uint8Array): string =>
  Buffer.from(bytes).toString("base64url");

const fromB64Url = (text: string): Uint8Array<ArrayBuffer> =>
  new Uint8Array(Buffer.from(text, "base64url"));

const importKey = async (keyText: string): Promise<CryptoKey> => {
  const digest = await crypto.subtle.digest(
    "SHA-256",
    new TextEncoder().encode(keyText)
  );
  return crypto.subtle.importKey("raw", digest, "AES-GCM", false, [
    "encrypt",
    "decrypt",
  ]);
};

export const sealSecret = async (
  keyText: string,
  plaintext: string
): Promise<string> => {
  const nonce = crypto.getRandomValues(new Uint8Array(NONCE_BYTES));
  const ciphertext = await crypto.subtle.encrypt(
    { iv: nonce, name: "AES-GCM" },
    await importKey(keyText),
    new TextEncoder().encode(plaintext)
  );
  return `v1:${toB64Url(nonce)}:${toB64Url(new Uint8Array(ciphertext))}`;
};

export const openSecret = async (
  keyText: string,
  envelope: string
): Promise<string> => {
  const [version, nonce, ciphertext, ...rest] = envelope.split(":");
  if (version !== "v1" || !nonce || !ciphertext || rest.length > 0) {
    throw new Error("Malformed secret envelope.");
  }
  const plaintext = await crypto.subtle.decrypt(
    { iv: fromB64Url(nonce), name: "AES-GCM" },
    await importKey(keyText),
    fromB64Url(ciphertext)
  );
  return new TextDecoder().decode(plaintext);
};
