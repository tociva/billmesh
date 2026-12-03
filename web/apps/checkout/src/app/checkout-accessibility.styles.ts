// These rules are attached to the checkout root component so the tested
// accessibility contract is the same CSS Angular ships to the browser.
export const CHECKOUT_ACCESSIBILITY_STYLES = `
  :host {
    display: block;
    min-width: 20rem;
  }

  .checkout-card {
    overflow-wrap: anywhere;
  }

  button:focus-visible,
  [data-checkout-status]:focus-visible {
    outline: 3px solid #111827;
    outline-offset: 3px;
  }

  @media (max-width: 30rem) {
    .checkout-shell {
      padding: 0;
      place-items: stretch;
    }

    .checkout-card {
      min-height: 100vh;
      border-inline: 0;
      border-bottom: 0;
      border-radius: 0;
      box-shadow: none;
    }

    .actions,
    button {
      width: 100%;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    *,
    *::before,
    *::after {
      scroll-behavior: auto !important;
      animation-duration: 0.01ms !important;
      animation-iteration-count: 1 !important;
      transition-duration: 0.01ms !important;
    }
  }

  @media (forced-colors: active) {
    .checkout-card,
    button {
      border: 2px solid CanvasText;
    }
  }
`;
