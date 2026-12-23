"use strict";

import "./checkout-brand.js";

const result = document.getElementById("checkout-result");
const link = document.getElementById("return-link");
const countdown = document.getElementById("return-countdown");
const destination = link?.href ?? "";

if (result?.dataset.autoReturn === "true" && link && countdown && destination) {
  let remaining = 3;
  const interval = window.setInterval(() => {
    remaining -= 1;
    if (remaining <= 0) {
      window.clearInterval(interval);
      window.location.replace(destination);
      return;
    }
    countdown.textContent = `Returning in ${remaining} ${remaining === 1 ? "second" : "seconds"}…`;
  }, 1000);
}
