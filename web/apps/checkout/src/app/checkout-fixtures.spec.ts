import { sanitizeDisplayModel } from './branding';
import {
  parseLaunchData,
  parseSessionView,
  tokenFromPath,
} from './checkout-api.service';
import { formatMinorUnits } from './money';

describe('checkout display and API contracts', () => {
  it('formats integer minor units without losing large-value precision', () => {
    expect(formatMinorUnits('1234', 'USD', 'en-US')).toBe('$12.34');
    expect(formatMinorUnits('900719925474099312345', 'USD', 'en-US')).toContain(
      '9,007,199,254,740,993,123.45',
    );
    expect(formatMinorUnits('500', 'JPY', 'ja-JP')).toContain('500');
  });

  it('sanitizes branding and permits logos only from configured asset origins', () => {
    const safe = sanitizeDisplayModel(
      {
        merchant: {
          displayName: '<b>Merchant</b>',
          logoUrl: 'https://evil.example/logo.svg',
          accentColor: 'expression(red)',
        },
        productName: '<script>Product</script>',
        itemName: 'Growth',
        itemDescription: 'Description',
        amountMinor: '129900',
        currency: 'INR',
      },
      ['https://assets.billme.sh'],
    );
    expect(safe.merchant.logoUrl).toBeNull();
    expect(safe.merchant.accentColor).toBe('#3157d5');
    expect(safe.merchant.displayName).toBe('<b>Merchant</b>');
  });

  it('allowlists the hosted display response and rejects provider secrets', () => {
    const view = parseSessionView(sessionPayload('requires_payment'));
    expect(view.display.itemName).toBe('Growth');
    expect(view).not.toHaveProperty('account');
    expect(view).not.toHaveProperty('catalogue');
    expect(() =>
      parseLaunchData({
        adapter: 'razorpay',
        mode: 'sdk',
        sdk_url: 'https://checkout.razorpay.com/v1/checkout.js',
        config: { key_secret: 'no' },
      }),
    ).toThrow('unsafe');
  });

  it('accepts only an opaque session path', () => {
    expect(tokenFromPath('/session/' + 'a'.repeat(40))).toBe('a'.repeat(40));
    expect(() => tokenFromPath('/app?token=secret')).toThrow('invalid');
  });
});

export function sessionPayload(state: string): Record<string, unknown> {
  return {
    state,
    expires_at: '2026-11-30T13:00:00Z',
    success_url: 'https://app.example/success',
    cancel_url: 'https://app.example/cancel',
    failure_code: null,
    display: {
      merchant: {
        display_name: 'Tociva',
        logo_url: 'https://assets.billme.sh/logo.svg',
        accent_color: '#3157d5',
      },
      product_name: 'Daybook',
      item_name: 'Growth',
      item_description: 'Growth plan',
      amount_minor: '129900',
      currency: 'INR',
    },
  };
}
