const HUB_BASE = "http://127.0.0.1:28791";

chrome.sidePanel
  .setPanelBehavior({ openPanelOnActionClick: true })
  .catch(() => {});

chrome.commands.onCommand.addListener(async (command) => {
  if (command === "toggle_projects_sidebar") {
    try {
      const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
      if (tab && tab.id) {
        chrome.tabs.sendMessage(tab.id, { type: "toggle_project_sidebar" }).catch(() => {});
      }
    } catch (e) {}
  }
});

chrome.runtime.onMessage.addListener((msg, sender, sendResponse) => {
  if (!msg || typeof msg !== "object") return false;

  if (msg.type === "hub_fetch") {
    const path = String(msg.path || "");
    if (!path.startsWith("/")) {
      sendResponse({ ok: false, error: "invalid path" });
      return false;
    }
    const opts = {
      method: msg.method || "GET",
      cache: "no-store",
      headers: {}
    };
    if (msg.body !== undefined) {
      opts.headers["Content-Type"] = "application/json";
      opts.body = typeof msg.body === "string" ? msg.body : JSON.stringify(msg.body);
    }
    const ctrl = new AbortController();
    const timeoutMs = msg.timeoutMs || 6000;
    const timer = setTimeout(() => ctrl.abort(), timeoutMs);
    opts.signal = ctrl.signal;

    fetch(HUB_BASE + path, opts)
      .then(async (resp) => {
        clearTimeout(timer);
        const text = await resp.text();
        let data = null;
        try { data = JSON.parse(text); } catch (e) { data = { raw: text }; }
        sendResponse({ ok: resp.ok, status: resp.status, data, error: resp.ok ? "" : text });
      })
      .catch((err) => {
        clearTimeout(timer);
        sendResponse({ ok: false, status: 0, error: String(err && err.message ? err.message : err) });
      });
    return true; // keep channel open for async response
  }

  if (msg.type === "open_sidepanel") {
    const winId = sender && sender.tab ? sender.tab.windowId : undefined;
    if (winId && chrome.sidePanel && chrome.sidePanel.open) {
      chrome.sidePanel.open({ windowId: winId })
        .then(() => sendResponse({ ok: true }))
        .catch((err) => sendResponse({ ok: false, error: String(err) }));
      return true;
    }
    sendResponse({ ok: false, error: "sidePanel.open unavailable" });
    return false;
  }

  return false;
});
