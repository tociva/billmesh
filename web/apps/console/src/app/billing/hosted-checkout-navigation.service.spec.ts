import { signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { AuthStore } from '@billmesh/auth';
import type { Checkout } from './billing.models';
import {
  HOSTED_CHECKOUT_NAVIGATE,
  HostedCheckoutNavigationService,
} from './hosted-checkout-navigation.service';

const checkout: Checkout = {
  presentation: 'redirect',
  url: 'https://checkout.billme.sh/session/opaque',
  expires_at: '2026-12-01T12:30:00Z',
  success_url: 'http://localhost/app?checkout_result=success',
  cancel_url: 'http://localhost/app?checkout_result=cancel',
};

describe('HostedCheckoutNavigationService', () => {
  const session = signal({
    context: {
      application: 'daybook',
      environment: 'development',
      organization_id: 'org-1',
    },
  });
  const navigate = vi.fn();

  beforeEach(() => {
    sessionStorage.clear();
    navigate.mockClear();
    session.set({
      context: {
        application: 'daybook',
        environment: 'development',
        organization_id: 'org-1',
      },
    });
    TestBed.configureTestingModule({
      providers: [
        HostedCheckoutNavigationService,
        { provide: AuthStore, useValue: { session } },
        { provide: HOSTED_CHECKOUT_NAVIGATE, useValue: navigate },
      ],
    });
  });

  it('stores only scoped Billmesh resource identity before redirecting', () => {
    const service = TestBed.inject(HostedCheckoutNavigationService);

    service.open('credit_pack_purchase', 'purchase-1', checkout);

    expect(navigate).toHaveBeenCalledWith(checkout.url);
    expect(service.pending('credit_pack_purchase')).toMatchObject({
      resourceId: 'purchase-1',
      context: 'daybook\ndevelopment\norg-1',
    });
    expect(JSON.stringify(sessionStorage)).not.toMatch(/token|provider|order/i);
  });

  it('discards pending checkout when authenticated workspace changes', () => {
    const service = TestBed.inject(HostedCheckoutNavigationService);
    service.open('subscription_transition', 'transition-1', checkout);
    session.set({
      context: {
        application: 'daybook',
        environment: 'development',
        organization_id: 'org-2',
      },
    });

    expect(service.pending('subscription_transition')).toBeNull();
  });

  it('does not let the other checkout component consume the pending return', () => {
    const service = TestBed.inject(HostedCheckoutNavigationService);
    service.open('credit_pack_purchase', 'purchase-1', checkout);

    expect(service.pending('subscription_transition')).toBeNull();
    expect(service.pending('credit_pack_purchase')).toMatchObject({
      resourceId: 'purchase-1',
    });
  });

  it('builds registered same-origin return URLs and rejects unsafe targets', () => {
    const service = TestBed.inject(HostedCheckoutNavigationService);
    const urls = service.returnUrls('credit_pack_purchase');

    expect(new URL(urls.successUrl).origin).toBe(location.origin);
    expect(urls.successUrl).toContain('checkout_result=success');
    expect(urls.cancelUrl).toContain('checkout_result=cancel');
    expect(() =>
      service.open('credit_pack_purchase', 'purchase-1', {
        ...checkout,
        url: 'javascript:alert(1)',
      }),
    ).toThrow('invalid hosted checkout URL');
    expect(navigate).not.toHaveBeenCalled();
  });
});
