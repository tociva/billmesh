import { inject, Injectable } from '@angular/core';
import { CheckoutConfigService } from './checkout-config.service';
import type {
  CheckoutSessionView,
  ProviderLaunchData,
} from './checkout.models';

export const CHECKOUT_ENDPOINTS = {
  session: '/v1/hosted-checkout/session',
  launch: '/v1/hosted-checkout/session/launch',
  cancel: '/v1/hosted-checkout/session/cancel',
  status: '/v1/hosted-checkout/session/status',
} as const;

const object = (value: unknown): Record<string, unknown> => {
  if (typeof value !== 'object' || value === null)
    throw new Error('Checkout response is invalid.');
  return value as Record<string, unknown>;
};
const string = (value: unknown): string => {
  if (typeof value !== 'string')
    throw new Error('Checkout response is invalid.');
  return value;
};

export function tokenFromPath(pathname: string): string {
  const match = /^\/session\/([A-Za-z0-9._~-]{40,200})$/.exec(pathname);
  if (!match?.[1]) throw new Error('This checkout link is invalid.');
  return match[1];
}

export function parseSessionView(value: unknown): CheckoutSessionView {
  const root = object(value);
  const display = object(root['display']);
  const merchant = object(display['merchant']);
  const state = string(root['state']);
  if (
    ![
      'requires_payment',
      'processing',
      'completed',
      'failed',
      'cancelled',
      'expired',
    ].includes(state)
  ) {
    throw new Error('Checkout response is invalid.');
  }
  return {
    state: state as CheckoutSessionView['state'],
    expiresAt: string(root['expires_at']),
    successUrl: string(root['success_url']),
    cancelUrl: string(root['cancel_url']),
    failureCode:
      typeof root['failure_code'] === 'string' ? root['failure_code'] : null,
    display: {
      merchant: {
        displayName: string(merchant['display_name']),
        logoUrl:
          typeof merchant['logo_url'] === 'string'
            ? merchant['logo_url']
            : null,
        accentColor: string(merchant['accent_color']),
      },
      productName: string(display['product_name']),
      itemName: string(display['item_name']),
      itemDescription:
        typeof display['item_description'] === 'string'
          ? display['item_description']
          : null,
      amountMinor: string(display['amount_minor']),
      currency: string(display['currency']),
    },
  };
}

export function parseLaunchData(value: unknown): ProviderLaunchData {
  const root = object(value);
  const config = object(root['config']);
  for (const key of Object.keys(config)) {
    if (/secret|password|webhook|private/i.test(key))
      throw new Error('Provider launch response is unsafe.');
    if (!['string', 'number', 'boolean'].includes(typeof config[key]))
      throw new Error('Provider launch response is invalid.');
  }
  const mode = string(root['mode']);
  if (mode !== 'sdk' && mode !== 'redirect')
    throw new Error('Provider launch response is invalid.');
  return {
    adapter: string(root['adapter']),
    mode,
    sdkUrl: typeof root['sdk_url'] === 'string' ? root['sdk_url'] : null,
    config: config as Record<string, string | number | boolean>,
  };
}

@Injectable({ providedIn: 'root' })
export class CheckoutApiService {
  private readonly config = inject(CheckoutConfigService);

  getSession(token: string): Promise<CheckoutSessionView> {
    return this.request(
      CHECKOUT_ENDPOINTS.session,
      token,
      'GET',
      parseSessionView,
    );
  }
  getStatus(token: string): Promise<CheckoutSessionView> {
    return this.request(
      CHECKOUT_ENDPOINTS.status,
      token,
      'GET',
      parseSessionView,
    );
  }
  launch(token: string): Promise<ProviderLaunchData> {
    return this.request(
      CHECKOUT_ENDPOINTS.launch,
      token,
      'POST',
      parseLaunchData,
    );
  }
  cancel(token: string): Promise<CheckoutSessionView> {
    return this.request(
      CHECKOUT_ENDPOINTS.cancel,
      token,
      'POST',
      parseSessionView,
    );
  }

  private async request<T>(
    path: string,
    token: string,
    method: 'GET' | 'POST',
    parse: (value: unknown) => T,
  ): Promise<T> {
    const response = await fetch(this.config.value.apiBaseUrl + path, {
      method,
      cache: 'no-store',
      credentials: 'omit',
      redirect: 'error',
      headers: {
        Accept: 'application/json',
        Authorization: `Checkout ${token}`,
        ...(method === 'POST' ? { 'Content-Type': 'application/json' } : {}),
      },
      body: method === 'POST' ? '{}' : undefined,
    });
    if (!response.ok)
      throw new Error(
        response.status === 410
          ? 'This checkout has expired.'
          : 'Secure checkout is temporarily unavailable.',
      );
    return parse(await response.json());
  }
}
