import { DOCUMENT } from '@angular/common';
import { Injectable, InjectionToken, inject, signal } from '@angular/core';
import { BillingApiService } from './billing-api.service';
import type {
  BillingSnapshot,
  SubscriptionTransition,
  TransitionStatus,
} from './billing.models';
import { HostedCheckoutNavigationService } from './hosted-checkout-navigation.service';

export type CheckoutViewState =
  | 'loading'
  | 'ready'
  | 'opening'
  | 'processing'
  | 'completed'
  | 'failed'
  | 'expired'
  | 'cancelled'
  | 'offline';

export const CHECKOUT_POLL_DELAYS = new InjectionToken<readonly number[]>(
  'CHECKOUT_POLL_DELAYS',
  { factory: () => [1000, 2000, 3000, 5000, 8000, 13000] },
);

export const CHECKOUT_SLEEP = new InjectionToken<
  (milliseconds: number) => Promise<void>
>('CHECKOUT_SLEEP', {
  factory: () => (milliseconds) =>
    new Promise((resolve) => globalThis.setTimeout(resolve, milliseconds)),
});

@Injectable({ providedIn: 'root' })
export class CheckoutFlowService {
  private readonly api = inject(BillingApiService);
  private readonly navigation = inject(HostedCheckoutNavigationService);
  private readonly document = inject(DOCUMENT);
  private readonly pollDelays = inject(CHECKOUT_POLL_DELAYS);
  private readonly sleep = inject(CHECKOUT_SLEEP);
  private initialized = false;
  private activeContext: string | null = null;

  readonly state = signal<CheckoutViewState>('loading');
  readonly message = signal('Loading your authoritative billing status…');
  readonly snapshot = signal<BillingSnapshot | null>(null);
  readonly transition = signal<SubscriptionTransition | null>(null);

  async initialize(force = false): Promise<void> {
    this.syncContext();
    if (this.initialized && !force) return;
    this.initialized = true;
    this.state.set('loading');
    this.message.set('Loading your authoritative billing status…');
    try {
      const pending = this.navigation.pending('subscription_transition');
      const snapshot = await this.refreshSnapshot();
      const transition = pending
        ? await this.api.getTransition(pending.resourceId)
        : snapshot.pending_transition
          ? await this.api.getTransition(snapshot.pending_transition.id)
          : null;
      this.transition.set(transition);
      if (!transition) {
        this.state.set('completed');
        this.message.set('Your billing status is up to date.');
        return;
      }
      if (this.applyTerminalState(transition.status, transition.id)) return;
      if (pending) {
        this.state.set('processing');
        this.message.set('Waiting for Billmesh to confirm your payment…');
        await this.pollTransition(transition.id);
        return;
      }
      if (transition.status === 'requires_payment' && transition.checkout) {
        this.state.set('ready');
        this.message.set('Secure checkout is ready.');
        return;
      }
      this.state.set('processing');
      this.message.set('Your payment is processing. Checking its status…');
      await this.pollTransition(transition.id);
    } catch (error) {
      this.setRequestError(error);
    }
  }

  pay(): void {
    this.syncContext();
    const transition = this.transition();
    if (
      !transition?.checkout ||
      transition.status !== 'requires_payment' ||
      this.state() === 'opening' ||
      this.state() === 'processing'
    ) {
      return;
    }
    this.state.set('opening');
    this.message.set('Redirecting to secure Billmesh checkout…');
    try {
      this.navigation.open(
        'subscription_transition',
        transition.id,
        transition.checkout,
      );
    } catch (error) {
      this.setRequestError(error);
    }
  }

  async retry(): Promise<void> {
    this.initialized = false;
    await this.initialize(true);
  }

  private async pollTransition(id: string): Promise<void> {
    for (const delay of this.pollDelays) {
      const transition = await this.api.getTransition(id);
      this.transition.set(transition);
      if (this.applyTerminalState(transition.status, transition.id)) {
        await this.refreshSnapshot();
        return;
      }
      this.state.set('processing');
      await this.sleep(delay);
    }
    this.state.set('processing');
    this.message.set(
      'Confirmation is taking longer than expected. Your billing status remains unchanged until Billmesh confirms it.',
    );
  }

  private applyTerminalState(status: TransitionStatus, id: string): boolean {
    if (status === 'completed') {
      this.navigation.clear('subscription_transition', id);
      this.state.set('completed');
      this.message.set('Payment confirmed. Your billing status is updated.');
      return true;
    }
    if (status === 'failed' || status === 'cancelled') {
      this.navigation.clear('subscription_transition', id);
      this.state.set(status);
      this.message.set(
        'The transition did not complete. You can safely retry.',
      );
      return true;
    }
    if (status === 'expired') {
      this.navigation.clear('subscription_transition', id);
      this.state.set('expired');
      this.message.set(
        'This checkout expired. Start a fresh checkout to continue.',
      );
      return true;
    }
    return false;
  }

  private async refreshSnapshot(): Promise<BillingSnapshot> {
    const snapshot = await this.api.getSnapshot();
    this.snapshot.set(snapshot);
    return snapshot;
  }

  private syncContext(): void {
    const context = this.navigation.contextKey();
    if (this.activeContext !== null && context !== this.activeContext) {
      this.initialized = false;
      this.snapshot.set(null);
      this.transition.set(null);
      this.state.set('loading');
    }
    this.activeContext = context;
  }

  private setRequestError(error: unknown): void {
    if (this.document.defaultView?.navigator.onLine === false) {
      this.state.set('offline');
      this.message.set('You appear to be offline. Reconnect, then retry.');
      return;
    }
    this.state.set('failed');
    this.message.set(
      error instanceof Error
        ? error.message
        : 'Checkout could not be completed.',
    );
  }
}
