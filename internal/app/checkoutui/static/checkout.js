(() => {
  "use strict";

  const endpoints = {
    session: "/v1/hosted-checkout/session",
    status: "/v1/hosted-checkout/session/status",
    launch: "/v1/hosted-checkout/session/launch",
    cancel: "/v1/hosted-checkout/session/cancel",
  };
  const messages = {
    loading: "Preparing secure checkout…",
    requires_payment: "Review the details, then continue to secure payment.",
    launching: "Opening secure payment…",
    processing: "Verifying payment securely… Keep this page open.",
    completed: "Payment confirmed. Returning you to the application…",
    failed: "Payment could not be completed. No provider error details were shared.",
    cancelled: "Checkout was cancelled. Returning you to the application…",
    expired: "This checkout link has expired. Return to the application to start again.",
    offline: "You appear to be offline. Reconnect and retry to check the authoritative status.",
  };
  const elements = {
    merchant: document.getElementById("merchant-name"),
    title: document.getElementById("checkout-title"),
    status: document.getElementById("checkout-status"),
    message: document.getElementById("status-message"),
    statusText: document.getElementById("status-text"),
    summary: document.getElementById("checkout-summary"),
    product: document.getElementById("product-name"),
    item: document.getElementById("item-name"),
    amount: document.getElementById("amount"),
    description: document.getElementById("item-description"),
    pay: document.getElementById("pay-button"),
    cancel: document.getElementById("cancel-button"),
    retry: document.getElementById("retry-button"),
  };
  const tokenMatch = /^\/session\/([A-Za-z0-9._~-]{40,200})$/.exec(window.location.pathname);
  const token = tokenMatch?.[1] ?? "";
  let state = "loading";
  let launchInFlight = false;

  const object = (value) => {
    if (typeof value !== "object" || value === null || Array.isArray(value)) throw new Error("invalid response");
    return value;
  };
  const string = (value) => {
    if (typeof value !== "string") throw new Error("invalid response");
    return value;
  };
  const text = (value, maximum, fallback) => {
    const normalized = typeof value === "string" ? value.trim() : "";
    return normalized ? normalized.slice(0, maximum) : fallback;
  };

  function setState(next) {
    const changed = state !== next;
    state = next;
    const busy = ["loading", "launching", "processing"].includes(next);
    elements.status.dataset.state = next;
    elements.status.setAttribute("aria-busy", String(busy));
    elements.statusText.textContent = messages[next] ?? messages.failed;
    elements.message.classList.toggle("status-error", ["failed", "expired", "offline"].includes(next));
    elements.pay.hidden = next !== "requires_payment";
    elements.cancel.hidden = next !== "requires_payment";
    elements.retry.hidden = !["failed", "offline"].includes(next);
    if (changed && ["failed", "expired", "offline"].includes(next)) {
      queueMicrotask(() => elements.status.focus());
    }
  }

  async function request(path, method = "GET") {
    if (!token) throw new Error("invalid checkout link");
    const response = await fetch(path, {
      method,
      cache: "no-store",
      credentials: "omit",
      redirect: "error",
      headers: {
        Accept: "application/json",
        Authorization: `Checkout ${token}`,
        ...(method === "POST" ? { "Content-Type": "application/json" } : {}),
      },
      body: method === "POST" ? "{}" : undefined,
    });
    if (!response.ok) {
      const error = new Error("checkout request failed");
      error.expired = response.status === 410;
      throw error;
    }
    return response.json();
  }

  function parseSession(value) {
    const root = object(value);
    const display = object(root.display);
    const merchant = object(display.merchant);
    const next = string(root.state);
    if (!["requires_payment", "processing", "completed", "failed", "cancelled", "expired"].includes(next)) throw new Error("invalid state");
    const amountMinor = string(display.amount_minor);
    const currency = string(display.currency);
    if (!/^\d{1,20}$/.test(amountMinor) || !/^[A-Z]{3}$/.test(currency)) throw new Error("invalid money");
    return {
      state: next,
      successUrl: string(root.success_url),
      cancelUrl: string(root.cancel_url),
      display: {
        merchantName: text(merchant.display_name, 80, "Merchant"),
        productName: text(display.product_name, 120, "Product"),
        itemName: text(display.item_name, 120, "Purchase"),
        itemDescription: text(display.item_description, 240, ""),
        amountMinor,
        currency,
      },
    };
  }

  function formatMoney(amountMinor, currency) {
    const formatter = new Intl.NumberFormat(undefined, { style: "currency", currency });
    const digits = formatter.resolvedOptions().maximumFractionDigits ?? 2;
    const divisor = 10n ** BigInt(digits);
    const amount = BigInt(amountMinor);
    const major = amount / divisor;
    if (digits === 0) return formatter.format(major);
    const minor = (amount % divisor).toString().padStart(digits, "0");
    const wholeFormatter = new Intl.NumberFormat(undefined, {
      style: "currency",
      currency,
      minimumFractionDigits: 0,
      maximumFractionDigits: 0,
    });
    const parts = wholeFormatter.formatToParts(major);
    const decimal = new Intl.NumberFormat().formatToParts(1.1).find((part) => part.type === "decimal")?.value ?? ".";
    let lastNumeric = -1;
    parts.forEach((part, index) => {
      if (part.type === "integer" || part.type === "group") lastNumeric = index;
    });
    parts.splice(lastNumeric + 1, 0, { type: "decimal", value: decimal }, { type: "fraction", value: minor });
    return parts.map((part) => part.value).join("");
  }

  function applySession(view) {
    elements.merchant.textContent = view.display.merchantName;
    elements.title.textContent = view.display.itemName;
    elements.product.textContent = view.display.productName;
    elements.item.textContent = view.display.itemName;
    elements.amount.textContent = formatMoney(view.display.amountMinor, view.display.currency);
    elements.summary.hidden = false;
    elements.description.textContent = view.display.itemDescription;
    elements.description.hidden = !view.display.itemDescription;
    setState(view.state);
    if (view.state === "completed") window.location.assign(view.successUrl);
    if (view.state === "cancelled") window.location.assign(view.cancelUrl);
    return view;
  }

  async function initialize(force = false) {
    if (!force && state !== "loading") return;
    setState("loading");
    try {
      const view = applySession(parseSession(await request(endpoints.session)));
      if (view.state === "processing") await poll();
    } catch (error) {
      failSafely(error);
    }
  }

  async function poll() {
    for (const delay of [1000, 2000, 5000]) {
      if (state !== "processing") return;
      await new Promise((resolve) => window.setTimeout(resolve, delay));
      applySession(parseSession(await request(endpoints.status)));
    }
  }

  function parseLaunch(value) {
    const root = object(value);
    if (string(root.adapter) !== "razorpay" || string(root.mode) !== "sdk" || string(root.sdk_url) !== "https://checkout.razorpay.com/v1/checkout.js") throw new Error("provider unavailable");
    const config = object(root.config);
    for (const [key, item] of Object.entries(config)) {
      if (/secret|password|webhook|private/i.test(key) || !["string", "number", "boolean"].includes(typeof item)) throw new Error("unsafe provider response");
    }
    if (typeof config.key !== "string" || typeof config.order_id !== "string") throw new Error("invalid provider response");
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
      script.addEventListener("error", () => reject(new Error("provider unavailable")), { once: true });
      document.head.append(script);
    });
  }

  async function refreshAfterProviderSignal() {
    setState("processing");
    try {
      applySession(parseSession(await request(endpoints.status)));
      await poll();
    } catch (error) {
      failSafely(error);
    }
  }

  async function launch() {
    if (state !== "requires_payment" || launchInFlight) return;
    launchInFlight = true;
    setState("launching");
    try {
      const config = parseLaunch(await request(endpoints.launch, "POST"));
      await loadRazorpay();
      if (typeof window.Razorpay !== "function") throw new Error("provider unavailable");
      const instance = new window.Razorpay({
        ...config,
        handler: () => void refreshAfterProviderSignal(),
        modal: { ondismiss: () => void refreshAfterProviderSignal() },
      });
      instance.on("payment.failed", () => void refreshAfterProviderSignal());
      instance.open();
    } catch (error) {
      failSafely(error);
    } finally {
      launchInFlight = false;
    }
  }

  async function cancel() {
    if (state !== "requires_payment") return;
    try {
      applySession(parseSession(await request(endpoints.cancel, "POST")));
    } catch (error) {
      failSafely(error);
    }
  }

  function failSafely(error) {
    setState(window.navigator.onLine === false ? "offline" : error?.expired ? "expired" : "failed");
  }

  elements.pay.addEventListener("click", () => void launch());
  elements.cancel.addEventListener("click", () => void cancel());
  elements.retry.addEventListener("click", () => void initialize(true));
  window.addEventListener("online", () => void initialize(true));
  window.addEventListener("pageshow", (event) => { if (event.persisted) void initialize(true); });
  void initialize();
})();
