import type { Checkout, CreditPackPurchase } from './billing.models';

describe('Console checkout contract', () => {
  it('contains only the Billmesh redirect contract', () => {
    const checkout: Checkout = {
      presentation: 'redirect',
      url: 'https://checkout.billme.sh/session/opaque',
      expires_at: '2026-12-01T12:30:00Z',
      success_url: 'https://console.example/app?checkout_result=success',
      cancel_url: 'https://console.example/app?checkout_result=cancel',
    };
    const purchase: CreditPackPurchase = {
      id: 'purchase-1',
      credit_pack_id: 'pack-1',
      credits: 500,
      status: 'requires_payment',
      failure_code: null,
      revision: 1,
      checkout,
    };

    expect(Object.keys(checkout).sort()).toEqual([
      'cancel_url',
      'expires_at',
      'presentation',
      'success_url',
      'url',
    ]);
    expect(JSON.stringify(purchase)).not.toMatch(
      /provider|public_key|order_id|client_config|callback/i,
    );
  });
});
