import { TestBed } from '@angular/core/testing';
import { BillingApiService } from './billing-api.service';
import type { CreditPack, CreditPackPurchase } from './billing.models';
import {
  CREDIT_PACK_IDEMPOTENCY_KEY,
  CREDIT_PACK_POLL_DELAYS,
  CREDIT_PACK_SLEEP,
  CreditPackCheckoutFlowService,
} from './credit-pack-checkout-flow.service';
import { HostedCheckoutNavigationService } from './hosted-checkout-navigation.service';

const pack: CreditPack = {
  id: 'pack-1',
  name: 'Starter credits',
  credits: 500,
  price_minor: 9900,
  currency: 'INR',
  validity_days: 30,
};
const purchase: CreditPackPurchase = {
  id: 'purchase-1',
  credit_pack_id: pack.id,
  credits: pack.credits,
  status: 'requires_payment',
  failure_code: null,
  revision: 1,
  checkout: {
    presentation: 'redirect',
    url: 'https://checkout.billme.sh/session/opaque',
    expires_at: '2026-12-01T12:30:00Z',
    success_url: 'https://console.example/app?checkout_result=success',
    cancel_url: 'https://console.example/app?checkout_result=cancel',
  },
};

describe('CreditPackCheckoutFlowService', () => {
  let service: CreditPackCheckoutFlowService;
  let api: {
    listCreditPacks: ReturnType<typeof vi.fn>;
    createCreditPackPurchase: ReturnType<typeof vi.fn>;
    getCreditPackPurchase: ReturnType<typeof vi.fn>;
  };
  let navigation: {
    contextKey: ReturnType<typeof vi.fn>;
    pending: ReturnType<typeof vi.fn>;
    returnUrls: ReturnType<typeof vi.fn>;
    open: ReturnType<typeof vi.fn>;
    clear: ReturnType<typeof vi.fn>;
  };

  beforeEach(() => {
    api = {
      listCreditPacks: vi.fn().mockResolvedValue([pack]),
      createCreditPackPurchase: vi.fn().mockResolvedValue(purchase),
      getCreditPackPurchase: vi.fn().mockResolvedValue(purchase),
    };
    navigation = {
      contextKey: vi.fn().mockReturnValue('daybook\ndev\norg-1'),
      pending: vi.fn().mockReturnValue(null),
      returnUrls: vi.fn().mockReturnValue({
        successUrl: 'https://console.example/app?checkout_result=success',
        cancelUrl: 'https://console.example/app?checkout_result=cancel',
      }),
      open: vi.fn(),
      clear: vi.fn(),
    };
    TestBed.configureTestingModule({
      providers: [
        CreditPackCheckoutFlowService,
        { provide: BillingApiService, useValue: api },
        { provide: HostedCheckoutNavigationService, useValue: navigation },
        { provide: CREDIT_PACK_IDEMPOTENCY_KEY, useValue: () => 'attempt-1' },
        { provide: CREDIT_PACK_POLL_DELAYS, useValue: [0, 0] },
        {
          provide: CREDIT_PACK_SLEEP,
          useValue: vi.fn().mockResolvedValue(undefined),
        },
      ],
    });
    service = TestBed.inject(CreditPackCheckoutFlowService);
  });

  it('creates one hosted purchase and redirects without provider fields', async () => {
    await service.initialize();
    await service.purchase(pack);

    expect(api.createCreditPackPurchase).toHaveBeenCalledWith(
      pack.id,
      'attempt-1',
      'https://console.example/app?checkout_result=success',
      'https://console.example/app?checkout_result=cancel',
    );
    expect(navigation.open).toHaveBeenCalledWith(
      'credit_pack_purchase',
      purchase.id,
      purchase.checkout,
    );
  });

  it('polls the purchase after return until Billmesh completes it', async () => {
    navigation.pending.mockReturnValue({
      kind: 'credit_pack_purchase',
      resourceId: purchase.id,
      context: 'daybook\ndev\norg-1',
    });
    api.getCreditPackPurchase
      .mockResolvedValueOnce({ ...purchase, checkout: null })
      .mockResolvedValueOnce({
        ...purchase,
        checkout: null,
        status: 'processing',
      })
      .mockResolvedValueOnce({
        ...purchase,
        checkout: null,
        status: 'completed',
      });

    await service.initialize();

    expect(service.state()).toBe('completed');
    expect(service.message()).toContain('credits are available');
    expect(navigation.clear).toHaveBeenCalledWith(
      'credit_pack_purchase',
      purchase.id,
    );
  });

  it.each(['failed', 'cancelled', 'expired'] as const)(
    'shows provider-neutral terminal state %s',
    async (status) => {
      navigation.pending.mockReturnValue({
        kind: 'credit_pack_purchase',
        resourceId: purchase.id,
        context: 'daybook\ndev\norg-1',
      });
      api.getCreditPackPurchase.mockResolvedValue({
        ...purchase,
        checkout: null,
        status,
      });

      await service.initialize();

      expect(service.state()).toBe(status);
      expect(service.message()).toContain('No credits were granted');
    },
  );

  it('drops purchase and idempotency state after workspace change', async () => {
    await service.initialize();
    await service.purchase(pack);
    navigation.contextKey.mockReturnValue('daybook\ndev\norg-2');
    navigation.open.mockClear();

    await service.initialize();
    await service.purchase(pack);

    expect(api.createCreditPackPurchase).toHaveBeenCalledTimes(2);
    expect(navigation.open).toHaveBeenCalledOnce();
  });
});
