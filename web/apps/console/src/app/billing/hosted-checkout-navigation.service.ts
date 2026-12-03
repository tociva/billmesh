import { DOCUMENT } from '@angular/common';
import { Injectable, InjectionToken, inject } from '@angular/core';
import { AuthStore } from '@billmesh/auth';
import type { Checkout } from './billing.models';

export type PendingCheckoutKind =
  'subscription_transition' | 'credit_pack_purchase';

interface PendingCheckout {
  readonly kind: PendingCheckoutKind;
  readonly resourceId: string;
  readonly context: string;
}

const STORAGE_KEY = 'billmesh.console.pending-checkout.v1';

export const HOSTED_CHECKOUT_NAVIGATE = new InjectionToken<
  (url: string) => void
>('HOSTED_CHECKOUT_NAVIGATE', {
  factory: () => {
    const document = inject(DOCUMENT);
    return (url) => {
      const location = document.defaultView?.location;
      if (!location)
        throw new Error('Hosted checkout requires a browser window.');
      location.assign(url);
    };
  },
});

@Injectable({ providedIn: 'root' })
export class HostedCheckoutNavigationService {
  private readonly document = inject(DOCUMENT);
  private readonly authStore = inject(AuthStore);
  private readonly navigate = inject(HOSTED_CHECKOUT_NAVIGATE);

  contextKey(): string {
    const context = this.authStore.session()?.context;
    return context
      ? `${context.application}\n${context.environment}\n${context.organization_id}`
      : '';
  }

  returnUrls(kind: PendingCheckoutKind): {
    successUrl: string;
    cancelUrl: string;
  } {
    const location = this.document.defaultView?.location;
    if (!location)
      throw new Error('Hosted checkout requires a browser window.');
    const success = new URL('/app', location.origin);
    success.searchParams.set('checkout_return', kind);
    success.searchParams.set('checkout_result', 'success');
    const cancel = new URL(success);
    cancel.searchParams.set('checkout_result', 'cancel');
    return { successUrl: success.toString(), cancelUrl: cancel.toString() };
  }

  open(
    kind: PendingCheckoutKind,
    resourceId: string,
    checkout: Checkout,
  ): void {
    const location = this.document.defaultView?.location;
    const storage = this.document.defaultView?.sessionStorage;
    if (!location || !storage) {
      throw new Error('Hosted checkout requires a browser window.');
    }
    const target = new URL(checkout.url);
    if (
      checkout.presentation !== 'redirect' ||
      (target.protocol !== 'https:' &&
        !(target.protocol === 'http:' && target.hostname === 'localhost'))
    ) {
      throw new Error('Billmesh returned an invalid hosted checkout URL.');
    }
    const pending: PendingCheckout = {
      kind,
      resourceId,
      context: this.contextKey(),
    };
    storage.setItem(STORAGE_KEY, JSON.stringify(pending));
    this.navigate(target.toString());
  }

  pending(kind: PendingCheckoutKind): PendingCheckout | null {
    const storage = this.document.defaultView?.sessionStorage;
    if (!storage) return null;
    const raw = storage.getItem(STORAGE_KEY);
    if (!raw) return null;
    try {
      const pending = JSON.parse(raw) as Partial<PendingCheckout>;
      if (
        (pending.kind !== 'subscription_transition' &&
          pending.kind !== 'credit_pack_purchase') ||
        typeof pending.resourceId !== 'string' ||
        pending.context !== this.contextKey()
      ) {
        storage.removeItem(STORAGE_KEY);
        return null;
      }
      if (pending.kind !== kind) return null;
      return pending as PendingCheckout;
    } catch {
      storage.removeItem(STORAGE_KEY);
      return null;
    }
  }

  clear(kind: PendingCheckoutKind, resourceId?: string): void {
    const pending = this.pending(kind);
    if (pending && (!resourceId || pending.resourceId === resourceId)) {
      this.document.defaultView?.sessionStorage.removeItem(STORAGE_KEY);
    }
  }
}
