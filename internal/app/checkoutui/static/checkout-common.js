"use strict";

import { applyCheckoutBrand } from "./checkout-brand.js";

const tokenMatch =
  /^\/session\/([A-Za-z0-9._~-]{40,200})(?:\/(?:processing|success|failure))?$/.exec(
    window.location.pathname,
  );
export const token = tokenMatch?.[1] ?? "";

export const endpoints = {
  session: "/v1/hosted-checkout/session",
  status: "/v1/hosted-checkout/session/status",
  launch: "/v1/hosted-checkout/session/launch",
  cancel: "/v1/hosted-checkout/session/cancel",
};

const object = (value) => {
  if (typeof value !== "object" || value === null || Array.isArray(value))
    throw new Error("invalid response");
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

export async function request(path, method = "GET") {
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

export function parseSession(value) {
  const root = object(value);
  const display = object(root.display);
  const merchant = object(display.merchant);
  const state = string(root.state);
  if (
    ![
      "requires_payment",
      "processing",
      "completed",
      "failed",
      "cancelled",
      "expired",
    ].includes(state)
  )
    throw new Error("invalid state");
  const amountMinor = string(display.amount_minor);
  const currency = string(display.currency);
  if (!/^\d{1,20}$/.test(amountMinor) || !/^[A-Z]{3}$/.test(currency))
    throw new Error("invalid money");
  return {
    state,
    display: {
      merchantName: text(merchant.display_name, 80, "Merchant"),
      logoUrl:
        merchant.logo_url === null ? "" : text(merchant.logo_url, 2048, ""),
      accentColor: /^#[0-9A-Fa-f]{6}$/.test(merchant.accent_color)
        ? merchant.accent_color.toUpperCase()
        : "#3157D5",
      productName: text(display.product_name, 120, "Product"),
      itemName: text(display.item_name, 120, "Purchase"),
      itemDescription: text(display.item_description, 240, ""),
      amountMinor,
      currency,
    },
  };
}

function formatMoney(amountMinor, currency) {
  const formatter = new Intl.NumberFormat(undefined, {
    style: "currency",
    currency,
  });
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
  const decimal =
    new Intl.NumberFormat()
      .formatToParts(1.1)
      .find((part) => part.type === "decimal")?.value ?? ".";
  let lastNumeric = -1;
  parts.forEach((part, index) => {
    if (part.type === "integer" || part.type === "group") lastNumeric = index;
  });
  parts.splice(
    lastNumeric + 1,
    0,
    { type: "decimal", value: decimal },
    { type: "fraction", value: minor },
  );
  return parts.map((part) => part.value).join("");
}

export function applySummary(view) {
  document.getElementById("merchant-name").textContent =
    view.display.merchantName;
  applyCheckoutBrand(view.display.accentColor);
  document.getElementById("product-name").textContent =
    view.display.productName;
  document.getElementById("item-name").textContent = view.display.itemName;
  document.getElementById("amount").textContent = formatMoney(
    view.display.amountMinor,
    view.display.currency,
  );
  document.getElementById("checkout-summary").hidden = false;
  const description = document.getElementById("item-description");
  description.textContent = view.display.itemDescription;
  description.hidden = !view.display.itemDescription;
}

export function sessionPage(page, source = "") {
  const base = `/session/${token}`;
  const path = page === "launch" ? base : `${base}/${page}`;
  return source ? `${path}?source=${encodeURIComponent(source)}` : path;
}

export function terminalPage(state) {
  return state === "completed"
    ? "success"
    : ["failed", "cancelled", "expired"].includes(state)
      ? "failure"
      : "";
}

export function delay(milliseconds) {
  return new Promise((resolve) => window.setTimeout(resolve, milliseconds));
}

function jitteredDelay(milliseconds, jitterMilliseconds) {
  if (milliseconds <= 0 || jitterMilliseconds <= 0) return milliseconds;
  const offset = Math.floor((Math.random() * 2 - 1) * jitterMilliseconds);
  return Math.max(250, milliseconds + offset);
}

// Polls only Billmesh's authoritative state. Provider browser callbacks remain
// navigation hints and never determine whether a payment succeeded.
export async function watchTerminalState(delays, options = {}) {
  const {
    continueOnError = false,
    jitterMilliseconds = 0,
    onView = () => {},
    shouldContinue = () => true,
  } = options;
  for (const wait of delays) {
    if (!shouldContinue()) return null;
    if (wait > 0) await delay(jitteredDelay(wait, jitterMilliseconds));
    if (!shouldContinue()) return null;
    try {
      const view = parseSession(await request(endpoints.status));
      onView(view);
      const page = terminalPage(view.state);
      if (page) return { page, view };
    } catch (error) {
      if (!continueOnError) throw error;
    }
  }
  return null;
}
