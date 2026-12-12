// The system web view has no working Notification, so the app provides a small
// one. It is fixed in place because a plugin sets its own afterwards, which
// needs permissions that a server's pages do not get.
Object.defineProperty(window, "Notification", {
  value: class {
    static permission = "granted";
    static requestPermission() { return Promise.resolve("granted"); }
    constructor(title, options = {}) {
      window.__TAURI_INTERNALS__.invoke("notify", { title: String(title), body: String(options.body ?? "") }).catch(console.error);
    }
    close() {}
  },
});
