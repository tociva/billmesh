"use strict";

import { applySummary, sessionPage, watchTerminalState } from "./checkout-common.js";

const status = document.getElementById("checkout-status");
const statusText = document.getElementById("status-text");
const retry = document.getElementById("retry-button");
const returnLink = document.getElementById("return-link");
let polling = false;

function setMessage(message, busy) {
  status.setAttribute("aria-busy", String(busy));
  statusText.textContent = message;
  retry.hidden = busy;
  returnLink.hidden = busy;
}

async function poll() {
  if (polling) return;
  polling = true;
  setMessage("Waiting for secure server confirmation…", true);
  try {
    const terminal = await watchTerminalState(
      [0, 1000, 2000, 5000, 5000, 5000, 5000, 5000, 5000, 5000, 5000, 5000, 5000],
      { onView: applySummary },
    );
    if (terminal) {
      window.location.replace(sessionPage(terminal.page, "processing_poll"));
      return;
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
