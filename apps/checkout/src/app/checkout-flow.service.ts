import {
  computed,
  inject,
  Injectable,
  InjectionToken,
  signal,
} from '@angular/core';
import { sanitizeDisplayModel } from './branding';
import { CheckoutApiService, tokenFromPath } from './checkout-api.service';
import { CheckoutConfigService } from './checkout-config.service';
import type {
  CheckoutSessionView,
  CheckoutViewState,
  PayableState,
} from './checkout.models';
import { ProviderLaunchService } from './provider-launch.service';

export const CHECKOUT_PATH = new InjectionToken<string>('CHECKOUT_PATH', {
  factory: () => window.location.pathname,
});
export const CHECKOUT_NAVIGATE = new InjectionToken<(url: string) => void>(
  'CHECKOUT_NAVIGATE',
  { factory: () => (url) => window.location.assign(url) },
);
export const CHECKOUT_SLEEP = new InjectionToken<
  (delay: number) => Promise<void>
>('CHECKOUT_SLEEP', {
  factory: () => (delay) =>
    new Promise((resolve) => window.setTimeout(resolve, delay)),
});

const messages: Record<CheckoutViewState, string> = {
  loading: 'Loading secure checkout…',
  requires_payment: 'Review the details, then continue to secure payment.',
  launching: 'Opening the secure payment window…',
  processing:
    'Payment confirmation is processing. You can safely keep this page open.',
  completed: 'Payment confirmed. Returning you to the application…',
  failed:
    'Payment could not be completed. No provider error details were shared.',
  cancelled: 'Checkout was cancelled. Returning you to the application…',
  expired:
    'This checkout link has expired. Return to the application to start again.',
  offline:
    'You appear to be offline. Reconnect and retry to check the authoritative status.',
};

@Injectable({ providedIn: 'root' })
export class CheckoutFlowService {
  private readonly api = inject(CheckoutApiService);
  private readonly provider = inject(ProviderLaunchService);
  private readonly config = inject(CheckoutConfigService);
  private readonly path = inject(CHECKOUT_PATH);
  private readonly navigate = inject(CHECKOUT_NAVIGATE);
  private readonly sleep = inject(CHECKOUT_SLEEP);
  private token = '';
  private initialized = false;
  private launchInFlight: Promise<void> | null = null;

  readonly state = signal<CheckoutViewState>('loading');
  readonly message = signal(messages.loading);
  readonly session = signal<CheckoutSessionView | null>(null);
  readonly busy = computed(() =>
    ['loading', 'launching', 'processing'].includes(this.state()),
  );

  async initialize(force = false): Promise<void> {
    if (this.initialized && !force) return;
    this.initialized = true;
    this.state.set('loading');
    this.message.set(messages.loading);
    try {
      this.token ||= tokenFromPath(this.path);
      this.apply(await this.api.getSession(this.token));
      if (this.state() === 'processing') await this.poll();
    } catch (error) {
      this.failSafely(error);
    }
  }

  async launch(): Promise<void> {
    if (this.state() !== 'requires_payment' || this.launchInFlight)
      return this.launchInFlight ?? Promise.resolve();
    this.state.set('launching');
    this.message.set(messages.launching);
    const operation = this.api
      .launch(this.token)
      .then((data) =>
        this.provider.launch(data, {
          success: () => void this.refreshAfterProviderSignal(),
          dismiss: () => void this.refreshAfterProviderSignal(),
          failure: () => void this.refreshAfterProviderSignal(),
        }),
      )
      .catch((error: unknown) => this.failSafely(error))
      .finally(() => {
        this.launchInFlight = null;
      });
    this.launchInFlight = operation;
    return operation;
  }

  async cancel(): Promise<void> {
    if (this.state() !== 'requires_payment') return;
    try {
      this.apply(await this.api.cancel(this.token));
    } catch (error) {
      this.failSafely(error);
    }
  }

  async retry(): Promise<void> {
    await this.initialize(true);
  }

  private async refreshAfterProviderSignal(): Promise<void> {
    this.state.set('processing');
    this.message.set(messages.processing);
    try {
      this.apply(await this.api.getStatus(this.token));
      await this.poll();
    } catch (error) {
      this.failSafely(error);
    }
  }

  private async poll(): Promise<void> {
    for (const delay of this.config.value.pollDelaysMs) {
      if (this.state() !== 'processing') return;
      await this.sleep(delay);
      this.apply(await this.api.getStatus(this.token));
    }
  }

  private apply(view: CheckoutSessionView): void {
    const safe = {
      ...view,
      display: sanitizeDisplayModel(
        view.display,
        this.config.value.assetOrigins,
      ),
    };
    this.session.set(safe);
    this.setState(safe.state);
    if (safe.state === 'completed') this.navigate(safe.successUrl);
    if (safe.state === 'cancelled') this.navigate(safe.cancelUrl);
  }

  private setState(state: PayableState): void {
    this.state.set(state);
    this.message.set(messages[state]);
  }

  private failSafely(error: unknown): void {
    void error;
    const offline = window.navigator.onLine === false;
    this.state.set(offline ? 'offline' : 'failed');
    this.message.set(messages[offline ? 'offline' : 'failed']);
  }
}
