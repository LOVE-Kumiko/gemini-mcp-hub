const LIVE_URL = "http://127.0.0.1:28791/live";
const STATE_URL = "http://127.0.0.1:28791/api/live/state";

const frame = document.getElementById("liveFrame");
const offline = document.getElementById("offlineBox");
const retryBtn = document.getElementById("retryBtn");

let connected = false;

async function checkHub() {
  try {
    const ctrl = new AbortController();
    const t = setTimeout(() => ctrl.abort(), 1500);
    const r = await fetch(STATE_URL, { signal: ctrl.signal, cache: "no-store" });
    clearTimeout(t);
    if (r.ok) {
      if (!connected) {
        connected = true;
        frame.src = LIVE_URL;
        frame.style.display = "block";
        offline.style.display = "none";
      }
      return;
    }
  } catch (e) {}
  if (connected) {
    connected = false;
    frame.removeAttribute("src");
    frame.style.display = "none";
    offline.style.display = "flex";
  }
}

retryBtn.addEventListener("click", checkHub);
checkHub();
setInterval(checkHub, 4000);
