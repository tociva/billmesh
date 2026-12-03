import { DOCUMENT } from '@angular/common';
import { Injectable, InjectionToken, inject, signal } from '@angular/core';
import { BillingApiService } from './billing-api.service';
import type {
  CreditPack,
  CreditPackPurchase,
  PaidResourceStatus,
} from './billing.models';
import { HostedCheckoutNavigationService } from './hosted-checkout-navigation.service';

export type CreditPackCheckoutState =
  | 'loading'
  | 'ready'
  | 'opening'
  | 'processing'
  | 'completed'
  | 'failed'
  | 'expired'
  | 'cancelled'
  | 'offline';

export const CREDIT_PACK_IDEMPOTENCY_KEY = new InjectionToken<() => string>(
  'CREDIT_PACK_IDEMPOTENCY_KEY',
  { factory: () => () => globalThis.crypto.randomUUID() },
);

export const CREDIT_PACK_POLL_DELAYS = new InjectionToken<readonly number[]>(
  'CREDIT_PACK_POLL_DELAYS',
  { factory: () => [1000, 2000, 3000, 5000, 8000, 13000] },
);

export const CREDIT_PACK_SLEEP = new InjectionToken<
  (milliseconds: number) => Promise<void>
>('CREDIT_PACK_SLEEP', {
  factory: () => (milliseconds) =>
    new Promise((resolve) => globalThis.setTimeout(resolve, milliseconds)),
});

@Injectable({ providedIn: 'root' })
export class CreditPackCheckoutFlowService {
  private readonly api = inject(BillingApiService);
  private readonly navigation = inject(HostedCheckoutNavigationService);
  private readonly document = inject(DOCUMENT);
  private readonly createIdempotencyKey = inject(CREDIT_PACK_IDEMPOTENCY_KEY);
  private readonly pollDelays = inject(CREDIT_PACK_POLL_DELAYS);
  private readonly sleep = inject(CREDIT_PACK_SLEEP);
  private readonly idempotencyKeys = new Map<string, string>();
  private activeContext: string | null = null;

  readonly state = signal<CreditPackCheckoutState>('loading');
  readonly message = signal('Loading available credit packs…');
  readonly packs = signal<readonly CreditPack[]>([]);
  readonly selectedPackId = signal<string | null>(null);
  readonly purchaseResource = signal<CreditPackPurchase | null>(null);

  async initialize(): Promise<void> {
    this.syncContext();
    this.state.set('loading');
    this.message.set('Loading available credit packs…');
    try {
      this.packs.set(await this.api.listCreditPacks());
      const pending = this.navigation.pending('credit_pack_purchase');
      if (pending) {
        const purchase = await this.api.getCreditPackPurchase(
          pending.resourceId,
        );
        this.purchaseResource.set(purchase);
        this.selectedPackId.set(purchase.credit_pack_id);
        if (this.applyTerminalState(purchase)) return;
        this.state.set('processing');
        this.message.set(
          'Waiting for Billmesh to confirm your credit purchase…',
        );
        await this.pollPurchase(purchase.id);
        return;
      }
      this.state.set('ready');
      this.message.set(
        this.packs().length > 0
          ? 'Choose a credit pack.'
          : 'No credit packs are currently available.',
      );
    } catch (error) {
      this.setError(error);
    }
  }

  async purchase(pack: CreditPack): Promise<void> {
    this.syncContext();
    if (['loading', 'opening', 'processing'].includes(this.state())) return;
    this.selectedPackId.set(pack.id);
    this.state.set('opening');
    this.message.set('Creating secure Billmesh checkout…');
    try {
      const key =
        this.idempotencyKeys.get(pack.id) ?? this.createIdempotencyKey();
      this.idempotencyKeys.set(pack.id, key);
      const urls = this.navigation.returnUrls('credit_pack_purchase');
      const purchase = await this.api.createCreditPackPurchase(
        pack.id,
        key,
        urls.successUrl,
        urls.cancelUrl,
      );
      this.purchaseResource.set(purchase);
      if (purchase.status !== 'requires_payment' || !purchase.checkout) {
        if (!this.applyTerminalState(purchase)) {
          this.state.set('processing');
          this.message.set('Your payment is processing. Checking its status…');
          await this.pollPurchase(purchase.id);
        }
        return;
      }
      this.message.set('Redirecting to secure Billmesh checkout…');
      this.navigation.open(
        'credit_pack_purchase',
        purchase.id,
        purchase.checkout,
      );
    } catch (error) {
      this.setError(error);
    }
  }

  async retry(pack: CreditPack): Promise<void> {
    await this.purchase(pack);
  }

  private async pollPurchase(id: string): Promise<void> {
    for (const delay of this.pollDelays) {
      const purchase = await this.api.getCreditPackPurchase(id);
      this.purchaseResource.set(purchase);
      if (this.applyTerminalState(purchase)) return;
      this.state.set('processing');
      await this.sleep(delay);
    }
    this.state.set('processing');
    this.message.set(
      'Confirmation is taking longer than expected. Credits remain unchanged until Billmesh confirms the purchase.',
    );
  }

  private applyTerminalState(purchase: CreditPackPurchase): boolean {
    const status = purchase.status;
    if (
      status !== 'completed' &&
      status !== 'failed' &&
      status !== 'cancelled' &&
      status !== 'expired'
    ) {
      return false;
    }
    const messages: Record<
      Extract<
        PaidResourceStatus,
        'completed' | 'failed' | 'cancelled' | 'expired'
      >,
      string
    > = {
      completed: 'Payment confirmed. Your credits are available.',
      failed: 'The payment failed. No credits were granted.',
      cancelled: 'Checkout was cancelled. No credits were granted.',
      expired: 'This checkout expired. No credits were granted.',
    };
    const message = messages[status];
    this.navigation.clear('credit_pack_purchase', purchase.id);
    this.idempotencyKeys.delete(purchase.credit_pack_id);
    this.state.set(status);
    this.message.set(message);
    return true;
  }

  private syncContext(): void {
    const context = this.navigation.contextKey();
    if (this.activeContext !== null && context !== this.activeContext) {
      this.idempotencyKeys.clear();
      this.packs.set([]);
      this.selectedPackId.set(null);
      this.purchaseResource.set(null);
      this.state.set('loading');
    }
    this.activeContext = context;
  }

  private setError(error: unknown): void {
    const offline = this.document.defaultView?.navigator.onLine === false;
    this.state.set(offline ? 'offline' : 'failed');
    this.message.set(
      offline
        ? 'You appear to be offline. Reconnect, then retry.'
        : error instanceof Error
          ? error.message
          : 'Credit-pack checkout could not be completed.',
    );
  }
}
