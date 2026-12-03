import { CHECKOUT_ACCESSIBILITY_STYLES } from './checkout-accessibility.styles';
import {
  CHECKOUT_CONTENT_SECURITY_POLICY,
  CHECKOUT_SECURITY_HEADERS,
} from './checkout-security-policy';

describe('hosted checkout accessibility, responsive, and security assets', () => {
  it('retains mobile, zoom, focus, contrast, and reduced-motion safeguards', () => {
    expect(CHECKOUT_ACCESSIBILITY_STYLES).toContain(
      '@media (max-width: 30rem)',
    );
    expect(CHECKOUT_ACCESSIBILITY_STYLES).toContain('overflow-wrap: anywhere');
    expect(CHECKOUT_ACCESSIBILITY_STYLES).toContain(':focus-visible');
    expect(CHECKOUT_ACCESSIBILITY_STYLES).toContain(
      '@media (forced-colors: active)',
    );
    expect(CHECKOUT_ACCESSIBILITY_STYLES).toContain(
      '@media (prefers-reduced-motion: reduce)',
    );
    expect(CHECKOUT_ACCESSIBILITY_STYLES).toContain('min-width: 20rem');
  });

  it('ships no-store, no-referrer, clickjacking, and restrictive CSP headers', () => {
    expect(CHECKOUT_SECURITY_HEADERS['Cache-Control']).toBe('no-store');
    expect(CHECKOUT_SECURITY_HEADERS['Referrer-Policy']).toBe('no-referrer');
    expect(CHECKOUT_SECURITY_HEADERS['X-Frame-Options']).toBe('DENY');
    for (const value of [
      "default-src 'none'",
      "frame-ancestors 'none'",
      "object-src 'none'",
    ]) {
      expect(CHECKOUT_CONTENT_SECURITY_POLICY).toContain(value);
    }
    expect(CHECKOUT_CONTENT_SECURITY_POLICY).not.toContain('script-src *');
  });
});
