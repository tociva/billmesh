"use strict";

import {
  applySummary,
  endpoints,
  parseSession,
  request,
  sessionPage,
  terminalPage,
  watchTerminalState,
} from "./checkout-common.js";

const page = document.getElementById("checkout-page");
const status = document.getElementById("checkout-status");
const statusText = document.getElementById("status-text");
const pay = document.getElementById("pay-button");
const cancel = document.getElementById("cancel-button");
let launchInFlight = false;
let automaticLaunchConsumed = false;
let terminalWatchInFlight = false;
let terminalWatchGeneration = 0;
let navigationStarted = false;

const launchWatchDelays = [1000, 1000, ...Array(29).fill(2000)];

function setState(state, message) {
  const busy = state === "loading" || state === "launching";
  status.dataset.state = state;
  status.setAttribute("aria-busy", String(busy));
  statusText.textContent = message;
  pay.hidden = busy;
  cancel.hidden = busy;
}

function showFallback(message) {
  setState("requires_payment", message);
  pay.hidden = false;
  cancel.hidden = false;
}

function parseLaunch(value) {
  if (typeof value !== "object" || value === null || Array.isArray(value))
    throw new Error("invalid response");
  if (
    value.adapter !== "razorpay" ||
    value.mode !== "sdk" ||
    value.sdk_url !== "https://checkout.razorpay.com/v1/checkout.js"
  )
    throw new Error("provider unavailable");
  const config = value.config;
  if (typeof config !== "object" || config === null || Array.isArray(config))
    throw new Error("invalid provider response");
  for (const [key, item] of Object.entries(config)) {
    if (/secret|password|webhook|private/i.test(key))
      throw new Error("unsafe provider response");
    if (key === "theme") {
      if (
        typeof item !== "object" ||
        item === null ||
        Array.isArray(item) ||
        Object.keys(item).some((themeKey) => themeKey !== "color") ||
        !/^#[0-9A-Fa-f]{6}$/.test(item.color)
      )
        throw new Error("unsafe provider response");
      continue;
    }
    if (!["string", "number", "boolean"].includes(typeof item))
      throw new Error("unsafe provider response");
  }
  if (typeof config.key !== "string" || typeof config.order_id !== "string")
    throw new Error("invalid provider response");
  return config;
}

async function loadRazorpay() {
  if (typeof window.Razorpay === "function") return;
  await new Promise((resolve, reject) => {
    const script = document.createElement("script");
    script.src = "https://checkout.razorpay.com/v1/checkout.js";
    script.async = true;
    script.referrerPolicy = "no-referrer";
    script.addEventListener("load", resolve, { once: true });
    script.addEventListener(
      "error",
      () => reject(new Error("provider unavailable")),
      { once: true },
    );
    document.head.append(script);
  });
}

function navigate(page, replace = false, source = "") {
  if (navigationStarted) return;
  navigationStarted = true;
  terminalWatchGeneration += 1;
  if (replace) {
    window.location.replace(sessionPage(page, source));
  } else {
    window.location.assign(sessionPage(page, source));
  }
}

function continueToProcessing() {
  navigate("processing");
}

async function watchForServerCompletion() {
  if (terminalWatchInFlight || navigationStarted) return;
  terminalWatchInFlight = true;
  const generation = ++terminalWatchGeneration;
  try {
    const terminal = await watchTerminalState(launchWatchDelays, {
      continueOnError: true,
      jitterMilliseconds: 250,
      shouldContinue: () =>
        generation === terminalWatchGeneration && !navigationStarted,
    });
    if (terminal) navigate(terminal.page, true, "launch_poll");
  } finally {
    if (generation === terminalWatchGeneration) terminalWatchInFlight = false;
  }
}

async function launch() {
  if (launchInFlight) return;
  launchInFlight = true;
  setState("launching", "Opening secure payment…");
  try {
    const [launchResponse] = await Promise.all([
      request(endpoints.launch, "POST"),
      loadRazorpay(),
    ]);
    const config = parseLaunch(launchResponse);
    if (typeof window.Razorpay !== "function")
      throw new Error("provider unavailable");
    const instance = new window.Razorpay({
      ...config,
      handler: continueToProcessing,
      modal: {
        ondismiss: () =>
          showFallback(
            "Payment window closed. Open secure payment when you are ready.",
          ),
      },
    });
    instance.on("payment.failed", continueToProcessing);
    instance.open();
    void watchForServerCompletion();
  } catch (_error) {
    showFallback("Secure payment could not open automatically. Try again.");
    queueMicrotask(() => status.focus());
  } finally {
    launchInFlight = false;
  }
}

async function cancelCheckout() {
  pay.hidden = true;
  cancel.hidden = true;
  try {
    await request(endpoints.cancel, "POST");
    navigate("failure");
  } catch (_error) {
    showFallback(
      "Checkout could not be cancelled. Try again or return to the application.",
    );
  }
}

async function initialize() {
  try {
    const view = parseSession(await request(endpoints.session));
    applySummary(view);
    const terminal = terminalPage(view.state);
    if (terminal) {
      navigate(terminal, true, "initial_state");
      return;
    }
    if (view.state === "processing") {
      navigate("processing", true);
      return;
    }
    const autoLaunch =
      page.dataset.autoLaunch === "true" && !automaticLaunchConsumed;
    automaticLaunchConsumed = true;
    if (autoLaunch) {
      await launch();
    } else {
      showFallback("Review the details, then open secure payment.");
    }
  } catch (error) {
    showFallback(
      error?.expired
        ? "This checkout link has expired."
        : "Secure checkout is temporarily unavailable.",
    );
  }
}

pay.addEventListener("click", () => void launch());
cancel.addEventListener("click", () => void cancelCheckout());
window.addEventListener("pageshow", (event) => {
  if (event.persisted) {
    terminalWatchGeneration += 1;
    terminalWatchInFlight = false;
    navigationStarted = false;
    automaticLaunchConsumed = true;
    showFallback("Review the details, then open secure payment.");
  }
});
void initialize();
