"use strict";

import { applySummary, delay, endpoints, parseSession, request, sessionPage, terminalPage } from "./checkout-common.js";

const status = document.getElementById("checkout-status");
const statusText = document.getElementById("status-text");
const retry = document.getElementById("retry-button");
let polling = false;

function setMessage(message, busy) {
  status.setAttribute("aria-busy", String(busy));
  statusText.textContent = message;
  retry.hidden = busy;
}

async function checkStatus() {
  const view = parseSession(await request(endpoints.status));
  applySummary(view);
  const terminal = terminalPage(view.state);
  if (terminal) {
    window.location.replace(sessionPage(terminal));
    return true;
  }
  return false;
}

async function poll() {
  if (polling) return;
  polling = true;
  setMessage("Waiting for secure server confirmation…", true);
  try {
    for (const wait of [0, 1000, 2000, 5000, 5000, 5000, 5000, 5000, 5000, 5000, 5000, 5000, 5000]) {
      if (wait > 0) await delay(wait);
      if (await checkStatus()) return;
    }
    setMessage("Confirmation is taking longer than expected. You can check again or return to the application.", false);
  } catch (_error) {
    setMessage(window.navigator.onLine === false ? "You appear to be offline. Reconnect and check again." : "Status could not be checked. Try again.", false);
    queueMicrotask(() => status.focus());
  } finally {
    polling = false;
  }
}

retry.addEventListener("click", () => void poll());
window.addEventListener("online", () => void poll());
window.addEventListener("pageshow", (event) => { if (event.persisted) void poll(); });
void poll();
