import { TestBed } from '@angular/core/testing';
import { BillmeshApiClient } from '@billmesh/api-client';
import { of } from 'rxjs';
import { BillingApiService } from './billing-api.service';

describe('BillingApiService hosted checkout contract', () => {
  it('creates and polls a provider-neutral credit-pack purchase', async () => {
    const purchase = {
      id: 'purchase-1',
      credit_pack_id: 'pack-1',
      credits: 500,
      status: 'requires_payment' as const,
      failure_code: null,
      revision: 1,
      checkout: {
        presentation: 'redirect' as const,
        url: 'https://checkout.billme.sh/session/opaque',
        expires_at: '2026-12-01T12:30:00Z',
        success_url: 'https://console.example/app?checkout_result=success',
        cancel_url: 'https://console.example/app?checkout_result=cancel',
      },
    };
    const api = {
      get: vi.fn().mockReturnValue(of(purchase)),
      post: vi.fn().mockReturnValue(of(purchase)),
    };
    TestBed.configureTestingModule({
      providers: [
        BillingApiService,
        { provide: BillmeshApiClient, useValue: api },
      ],
    });
    const service = TestBed.inject(BillingApiService);

    await expect(
      service.createCreditPackPurchase(
        'pack-1',
        'attempt-1',
        'https://console.example/app?checkout_result=success',
        'https://console.example/app?checkout_result=cancel',
      ),
    ).resolves.toEqual(purchase);
    expect(api.post).toHaveBeenCalledWith(
      '/credit-pack-purchases',
      {
        credit_pack_id: 'pack-1',
        success_url: 'https://console.example/app?checkout_result=success',
        cancel_url: 'https://console.example/app?checkout_result=cancel',
      },
      { headers: { 'Idempotency-Key': 'attempt-1' } },
    );

    await expect(service.getCreditPackPurchase('purchase-1')).resolves.toEqual(
      purchase,
    );
    expect(api.get).toHaveBeenCalledWith('/credit-pack-purchases/purchase-1');
  });
});
