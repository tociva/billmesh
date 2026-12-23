"use strict";

export function applyCheckoutBrand(accentColor) {
  const normalized =
    typeof accentColor === "string" ? accentColor.trim().toUpperCase() : "";
  if (/^#[0-9A-F]{6}$/.test(normalized)) {
    document.documentElement.style.setProperty("--checkout-accent", normalized);
    const channels = [1, 3, 5].map(
      (offset) =>
        Number.parseInt(normalized.slice(offset, offset + 2), 16) / 255,
    );
    const linear = channels.map((channel) =>
      channel <= 0.03928 ? channel / 12.92 : ((channel + 0.055) / 1.055) ** 2.4,
    );
    const luminance =
      0.2126 * linear[0] + 0.7152 * linear[1] + 0.0722 * linear[2];
    document.documentElement.style.setProperty(
      "--checkout-accent-foreground",
      luminance > 0.179 ? "#111827" : "#FFFFFF",
    );
  }
}

const shell = document.querySelector(".checkout-shell");
applyCheckoutBrand(shell?.dataset.accent ?? "");

const logo = document.getElementById("merchant-logo");
logo?.addEventListener(
  "error",
  () => {
    logo.hidden = true;
  },
  { once: true },
);
