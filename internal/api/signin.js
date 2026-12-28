// The page a sign-in link opens runs this once (guard.go): it keeps the page's
// key where only Semper's own address can use it, and as a key the browser
// signs with and never shows, to Semper's page or to any other (DECISIONS 392).
// web/src/lib/session.ts reads it back.
(async () => {
  try {
    const done = (r) =>
      new Promise((ok, no) => {
        r.onsuccess = () => ok(r.result);
        r.onerror = () => no(r.error);
        r.onblocked = () => no(new Error("in use"));
      });
    const open = () => {
      const r = indexedDB.open("semper");
      r.onupgradeneeded = () => r.result.createObjectStore("keys");
      return done(r);
    };
    const word = new TextEncoder().encode(document.body.dataset.key);
    document.body.removeAttribute("data-key");
    const key = await crypto.subtle.importKey("raw", word, { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
    let db = await open();
    if (!db.objectStoreNames.contains("keys")) {
      // Another program that had this address left it.
      db.close();
      await done(indexedDB.deleteDatabase("semper"));
      db = await open();
    }
    const id = crypto.randomUUID();
    await new Promise((ok, no) => {
      const t = db.transaction("keys", "readwrite");
      t.oncomplete = ok;
      t.onabort = () => no(t.error);
      t.objectStore("keys").put({ id, key }, "page");
    });
    db.close();
    localStorage.setItem("semper.signedIn", id); // worth nothing: other tabs hear it, and go on
    location.replace("/");
  } catch {
    document.getElementById("no").hidden = false;
  }
})();
