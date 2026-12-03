import { Injectable } from '@angular/core';

export interface CheckoutRuntimeConfig {
  apiBaseUrl: string;
  assetOrigins: readonly string[];
  pollDelaysMs: readonly number[];
  releaseId: string;
}

function record(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null;
}

export function parseCheckoutConfig(value: unknown): CheckoutRuntimeConfig {
  if (!record(value)) throw new Error('Checkout configuration is invalid.');
  const apiBaseUrl = value['apiBaseUrl'];
  const assetOrigins = value['assetOrigins'];
  const pollDelaysMs = value['pollDelaysMs'];
  const releaseId = value['releaseId'];
  if (typeof apiBaseUrl !== 'string' || !/^https?:\/\//.test(apiBaseUrl)) {
    throw new Error('Checkout API origin is invalid.');
  }
  if (
    !Array.isArray(assetOrigins) ||
    !assetOrigins.every(
      (item) => typeof item === 'string' && item.startsWith('https://'),
    )
  ) {
    throw new Error('Checkout asset origins are invalid.');
  }
  if (
    !Array.isArray(pollDelaysMs) ||
    !pollDelaysMs.every(
      (item) => Number.isInteger(item) && item >= 0 && item <= 60_000,
    )
  ) {
    throw new Error('Checkout polling configuration is invalid.');
  }
  if (
    typeof releaseId !== 'string' ||
    !/^[A-Za-z0-9._-]{1,128}$/.test(releaseId)
  ) {
    throw new Error('Checkout release identifier is invalid.');
  }
  return {
    apiBaseUrl: apiBaseUrl.replace(/\/$/, ''),
    assetOrigins: assetOrigins as string[],
    pollDelaysMs: pollDelaysMs as number[],
    releaseId,
  };
}

@Injectable({ providedIn: 'root' })
export class CheckoutConfigService {
  private active: CheckoutRuntimeConfig | null = null;

  async load(): Promise<void> {
    const response = await fetch('/config/config.json', {
      cache: 'no-store',
      credentials: 'omit',
      redirect: 'error',
    });
    if (!response.ok) throw new Error('Checkout configuration is unavailable.');
    this.active = parseCheckoutConfig(await response.json());
  }

  get value(): CheckoutRuntimeConfig {
    if (!this.active) throw new Error('Checkout configuration has not loaded.');
    return this.active;
  }
}
