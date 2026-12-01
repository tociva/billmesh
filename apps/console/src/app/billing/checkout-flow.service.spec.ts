import { TestBed } from '@angular/core/testing';
import { BillingApiService } from './billing-api.service';
import type { BillingSnapshot, SubscriptionTransition } from './billing.models';
import {
  CHECKOUT_POLL_DELAYS,
  CHECKOUT_SLEEP,
  CheckoutFlowService,
} from './checkout-flow.service';
import { HostedCheckoutNavigationService } from './hosted-checkout-navigation.service';

const pendingSnapshot: BillingSnapshot = {
  revision: 4,
  subscription: null,
  pending_transition: { id: 'transition-1', status: 'requires_payment' },
};
const settledSnapshot: BillingSnapshot = {
  revision: 5,
  subscription: { status: 'active', effective_plan: { name: 'Growth' } },
  pending_transition: null,
};
const transition: SubscriptionTransition = {
  id: 'transition-1',
  plan_name: 'Growth',
  status: 'requires_payment',
  payment_id: 'payment-1',
  snapshot_url: '/v1/billing-snapshot',
  checkout: {
    presentation: 'redirect',
    url: 'https://checkout.billme.sh/session/opaque',
    expires_at: '2026-12-01T12:30:00Z',
    success_url: 'https://console.example/app?checkout_result=success',
    cancel_url: 'https://console.example/app?checkout_result=cancel',
  },
};

describe('CheckoutFlowService', () => {
  let service: CheckoutFlowService;
  let api: {
    getSnapshot: ReturnType<typeof vi.fn>;
    getTransition: ReturnType<typeof vi.fn>;
  };
  let navigation: {
    contextKey: ReturnType<typeof vi.fn>;
    pending: ReturnType<typeof vi.fn>;
    open: ReturnType<typeof vi.fn>;
    clear: ReturnType<typeof vi.fn>;
  };

  beforeEach(() => {
    api = {
      getSnapshot: vi.fn().mockResolvedValue(pendingSnapshot),
      getTransition: vi.fn().mockResolvedValue(transition),
    };
    navigation = {
      contextKey: vi.fn().mockReturnValue('daybook\ndev\norg-1'),
      pending: vi.fn().mockReturnValue(null),
      open: vi.fn(),
      clear: vi.fn(),
    };
    TestBed.configureTestingModule({
      providers: [
        CheckoutFlowService,
        { provide: BillingApiService, useValue: api },
        { provide: HostedCheckoutNavigationService, useValue: navigation },
        { provide: CHECKOUT_POLL_DELAYS, useValue: [0, 0] },
        {
          provide: CHECKOUT_SLEEP,
          useValue: vi.fn().mockResolvedValue(undefined),
        },
      ],
    });
    service = TestBed.inject(CheckoutFlowService);
  });

  it('redirects only to the hosted URL returned by Billmesh', async () => {
    await service.initialize();
    expect(service.state()).toBe('ready');

    service.pay();

    expect(navigation.open).toHaveBeenCalledWith(
      'subscription_transition',
      transition.id,
      transition.checkout,
    );
    expect(service.state()).toBe('opening');
  });

  it('polls the transition after returning and trusts only Billmesh state', async () => {
    navigation.pending.mockReturnValue({
      kind: 'subscription_transition',
      resourceId: transition.id,
      context: 'daybook\ndev\norg-1',
    });
    api.getSnapshot.mockResolvedValue(settledSnapshot);
    api.getTransition
      .mockResolvedValueOnce({ ...transition, checkout: null })
      .mockResolvedValueOnce({
        ...transition,
        checkout: null,
        status: 'processing',
      })
      .mockResolvedValueOnce({
        ...transition,
        checkout: null,
        status: 'completed',
      });

    await service.initialize();

    expect(service.state()).toBe('completed');
    expect(navigation.clear).toHaveBeenCalledWith(
      'subscription_transition',
      transition.id,
    );
    expect(api.getSnapshot).toHaveBeenCalledTimes(2);
  });

  it('clears in-memory checkout state when workspace context changes', async () => {
    await service.initialize();
    navigation.contextKey.mockReturnValue('daybook\ndev\norg-2');
    api.getSnapshot.mockResolvedValue(settledSnapshot);

    await service.initialize();

    expect(service.transition()).toBeNull();
    expect(service.snapshot()).toEqual(settledSnapshot);
  });

  it('keeps paid state pending while Billmesh remains non-terminal', async () => {
    api.getTransition.mockResolvedValue({
      ...transition,
      checkout: null,
      status: 'processing',
    });

    await service.initialize();

    expect(service.state()).toBe('processing');
    expect(service.message()).toContain('taking longer than expected');
  });
});
