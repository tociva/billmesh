import { Injectable } from '@angular/core';
import type { ProviderLaunchData, ProviderSignals } from './checkout.models';

export const PROVIDER_MODULES = {
  razorpay: {
    modulePath: './providers/razorpay.provider',
    load: () => import('./providers/razorpay.provider'),
  },
} as const;

@Injectable({ providedIn: 'root' })
export class ProviderLaunchService {
  async launch(
    data: ProviderLaunchData,
    signals: ProviderSignals,
  ): Promise<void> {
    if (data.adapter !== 'razorpay')
      throw new Error('Configured payment provider is unavailable.');
    const provider = await PROVIDER_MODULES.razorpay.load();
    await provider.launchRazorpay(data, signals);
  }
}
